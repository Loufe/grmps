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

// textResult returns the output, cut to maxText, then the error stream whole:
// a notice, or after a failure the error report with any write's outcome and
// recovery steps.
func textResult(out Output) *mcp.CallToolResult {
	var parts []string
	failed := out.Exit != 0
	switch {
	case !utf8.Valid(out.Stdout):
		failed = true
		parts = append(parts, fmt.Sprintf("The command printed %d bytes that are not text; use gramps_image to see an image.", len(out.Stdout)))
	case len(out.Stdout) > 0:
		parts = append(parts, cut(string(out.Stdout)))
	}
	if len(out.Stderr) > 0 {
		parts = append(parts, strings.ToValidUTF8(string(out.Stderr), "�"))
	}
	if out.Exit != 0 {
		parts = append(parts, "exit status "+strconv.Itoa(out.Exit))
	} else if len(parts) == 0 {
		parts = append(parts, "The command printed nothing.")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(parts, "\n")}}, IsError: failed}
}

// cut shortens text to at most maxText bytes, at the last line that fits or
// else a character boundary, and says how to ask for less.
func cut(text string) string {
	if len(text) <= maxText {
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
	return kept + fmt.Sprintf("[Output cut to %d of %d bytes; narrow it with --jq, --keys, --limit or a page size, or keep it whole with --save FILE.]\n", end, len(text))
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
		if len(out.Stdout) <= maxPictureBytes {
			return pictureResult(a, out.Stdout)
		}
		if size <= retryPictureSide {
			return failure(fmt.Sprintf("The picture is %d KB at %d pixels, over %d KB; ask for a smaller size or a region.", len(out.Stdout)/1000, size, maxPictureBytes/1000))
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
