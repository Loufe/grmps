package mcpserver

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxText bounds the output returned as text, which fills the assistant's context.
const maxText = 50_000

// A picture's longest side starts at the largest size assistants read without
// downscaling and drops once if the JPEG is too large for a tool result.
const (
	maxPictureSide   = 1568
	retryPictureSide = 1024
	maxPictureBytes  = 700_000
)

// maxKept bounds what a call holds of each stream. It is above
// maxPictureBytes, so a picture small enough to return arrives whole, and
// well above a write's report at the default limit of 25 records, which the
// server log keeps when it is too long to return.
const maxKept = 1 << 20

// Capture is one stream of a command run: its first maxKept bytes and how many
// it wrote, so a command that prints a whole file holds no more than that.
type Capture struct {
	kept []byte
	size int
}

func (c *Capture) Write(p []byte) (int, error) {
	c.size += len(p)
	c.kept = append(c.kept, p[:min(len(p), max(maxKept-len(c.kept), 0))]...)
	return len(p), nil
}

// text reports whether the stream is text, leaving out the last character
// when the stream was cut, since the cut may split it.
func (c Capture) text() bool {
	kept := c.kept
	if c.size > len(kept) {
		end := len(kept) - 1
		for end > 0 && end > len(kept)-utf8.UTFMax && !utf8.RuneStart(kept[end]) {
			end--
		}
		kept = kept[:max(end, 0)]
	}
	return utf8.Valid(kept)
}

// fits reports whether the stream is short enough to return whole.
func (c Capture) fits() bool { return c.size <= maxText }

// String is the stream as text, saying how much of it was kept.
func (c Capture) String() string {
	if !c.text() {
		return fmt.Sprintf("[%d bytes that are not text]\n", c.size)
	}
	text := strings.ToValidUTF8(string(c.kept), "�")
	if c.size > len(c.kept) {
		text += fmt.Sprintf("\n[Kept the first %d of %d bytes.]\n", len(c.kept), c.size)
	}
	return text
}

// textResult returns the output, cut to maxText, then the error stream: a
// notice, or after a failure the error report with any write's outcome and
// recovery steps.
func textResult(out Output) *mcp.CallToolResult {
	var parts []string
	failed := out.Exit != 0
	switch {
	case !out.Stdout.text():
		failed = true
		parts = append(parts, fmt.Sprintf("The command printed %d bytes that are not text; use gramps_image to see an image.", out.Stdout.size))
	case out.Stdout.size > 0:
		parts = append(parts, cut(out))
	}
	if out.Stderr.size > 0 {
		parts = append(parts, out.Stderr.String())
	}
	if out.Exit != 0 {
		parts = append(parts, "exit status "+strconv.Itoa(out.Exit))
	} else if len(parts) == 0 {
		parts = append(parts, "The command printed nothing.")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(parts, "\n")}}, IsError: failed}
}

// cut shortens the output to at most maxText bytes, at the last line that
// fits or else a character boundary, and says how to ask for less or, when
// the server log keeps the output, where the rest is.
func cut(out Output) string {
	text := string(out.Stdout.kept[:min(len(out.Stdout.kept), maxText+1)])
	if out.Stdout.fits() {
		return text
	}
	end := strings.LastIndexByte(text[:maxText], '\n') + 1
	if end == 0 {
		end = maxText
		for !utf8.RuneStart(text[end]) {
			end--
		}
	}
	kept := text[:end]
	if !strings.HasSuffix(kept, "\n") {
		kept += "\n"
	}
	if out.logged {
		return kept + fmt.Sprintf("[Output cut to %d of %d bytes; the user can read the first %d in the grmps server log. Check history list before repeating a write.]\n", end, out.Stdout.size, len(out.Stdout.kept))
	}
	return kept + fmt.Sprintf("[Output cut to %d of %d bytes; narrow it with --jq, --keys, --limit or a page size, or keep it whole with --save FILE.]\n", end, out.Stdout.size)
}

func picture(c call, a arguments) *mcp.CallToolResult {
	size := min(a.Size, maxPictureSide)
	for {
		line := []string{"media", "preview", "--image-format=jpeg", "--output=-", "--size=" + strconv.Itoa(size)}
		if a.Region != "" {
			line = append(line, "--region="+a.Region)
		}
		out := c.run(append(line, "--", a.Media), "")
		if out.Exit != 0 {
			return textResult(out)
		}
		if out.Stdout.size <= maxPictureBytes {
			return pictureResult(a, out.Stdout.kept)
		}
		if size <= retryPictureSide {
			return failure(fmt.Sprintf("The picture is %d KB at %d pixels, over %d KB; ask for a smaller size or a region.", out.Stdout.size/1000, size, maxPictureBytes/1000))
		}
		size = retryPictureSide
	}
}

func pictureResult(a arguments, data []byte) *mcp.CallToolResult {
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return failure("The media preview is not a JPEG image: " + err.Error())
	}
	caption := fmt.Sprintf("Media %s: %dx%d pixels, %d KB", a.Media, config.Width, config.Height, len(data)/1000)
	if a.Region != "" {
		caption += ", region " + a.Region
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: data, MIMEType: "image/jpeg"}, &mcp.TextContent{Text: caption}}}
}

func failure(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: message}}, IsError: true}
}
