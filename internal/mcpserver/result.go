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

// maxText bounds the bytes of command output returned across both text streams.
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

// textResult gives a failure's diagnostics the first share of the budget.
// Successful calls put their result first, so notices cannot crowd it out.
func textResult(out Output) *mcp.CallToolResult {
	var stdout, stderr inlineStream
	if out.Exit == 0 {
		stdout = out.Stdout.inline(maxText)
		stderr = out.Stderr.inline(maxText - len(stdout.prefix))
	} else {
		stderr = out.Stderr.inline(maxText)
		stdout = out.Stdout.inline(maxText - len(stderr.prefix))
	}

	var parts []string
	failed := out.Exit != 0 || !stdout.text
	switch {
	case !stdout.text:
		parts = append(parts, fmt.Sprintf("The command printed %d bytes that are not text; use gramps_image to see an image.", stdout.size))
	case stdout.size > 0:
		parts = append(parts, stdout.render("Output", out))
	}
	if stderr.size > 0 {
		parts = append(parts, stderr.render("Diagnostic output", out))
	}
	if out.Exit != 0 {
		parts = append(parts, "exit status "+strconv.Itoa(out.Exit))
	} else if len(parts) == 0 {
		parts = append(parts, "The command printed nothing.")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(parts, "\n")}}, IsError: failed}
}

type inlineStream struct {
	prefix string
	size   int
	text   bool
}

// inline keeps the last line that fits, or a whole-character prefix if the
// first line itself exceeds the available bytes.
func (c Capture) inline(limit int) inlineStream {
	stream := inlineStream{size: c.size, text: c.text()}
	if !stream.text || limit == 0 {
		return stream
	}
	if c.size <= limit {
		stream.prefix = string(c.kept)
		return stream
	}
	end := bytes.LastIndexByte(c.kept[:limit], '\n') + 1
	if end == 0 {
		end = limit
		for !utf8.RuneStart(c.kept[end]) {
			end--
		}
	}
	stream.prefix = string(c.kept[:end])
	return stream
}

func (s inlineStream) render(name string, out Output) string {
	if !s.text {
		return fmt.Sprintf("[%d bytes of %s that are not text]", s.size, strings.ToLower(name))
	}
	if len(s.prefix) == s.size {
		return s.prefix
	}
	kept := s.prefix
	if kept != "" && !strings.HasSuffix(kept, "\n") {
		kept += "\n"
	}
	return kept + fmt.Sprintf("[%s cut to %d of %d bytes; %s]\n", name, len(s.prefix), s.size, out.truncationAdvice(s.size))
}

func (out Output) truncationAdvice(size int) string {
	if out.logged {
		return fmt.Sprintf("the user can read the first %d in the grmps server log. Check history list before repeating a write.", min(size, maxKept))
	}
	if out.write {
		return "inspect affected records and history list before repeating a write."
	}
	return "narrow it with --jq, --keys, --limit or a page size, or keep it whole with --save FILE."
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
