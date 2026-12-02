package resource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/gen2brain/gav1d/avif"
)

// MaxRenditionBytes and MaxRenditionPixels bound a server rendition converted
// locally to PNG or JPEG.
const (
	MaxRenditionBytes  = 64 << 20
	MaxRenditionPixels = 32_000_000
)

// JPEGQuality keeps text in scanned documents legible at a fraction of PNG's size.
const JPEGQuality = 85

// MediaFileResult describes the bytes actually written, independently of the
// destination's extension. Source fields describe the server's rendition.
type MediaFileResult struct {
	Bytes, SourceBytes int64
	MIME, SourceMIME   string
}

func ValidateMediaImageFormat(view MediaFileView, format string) error {
	if format == "" || format == "native" {
		return nil
	}
	if view.Variant != "preview" && view.Variant != "thumbnail" && view.Variant != "crop" {
		return fmt.Errorf("image format %s requires a preview, thumbnail or crop; originals remain unchanged", format)
	}
	return nil
}

// MediaDownload is the receipt of a saved media view: the bytes written and the view's options, with the server rendition's type and size after a conversion.
type MediaDownload struct {
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id"`
	Variant  string `json:"variant"`
	MIME     string `json:"mime"`
	Bytes    int64  `json:"bytes"`
	*MediaSource
	*MediaTile
	Region []int `json:"region,omitempty"`
	Size   int   `json:"size,omitempty"`
}

// MediaSource is the server rendition a PNG or JPEG was converted from.
type MediaSource struct {
	MIME  string `json:"source_mime"`
	Bytes int64  `json:"source_bytes"`
}

// MediaTile is a map tile's zoom level and coordinates.
type MediaTile struct {
	Z int `json:"z"`
	X int `json:"x"`
	Y int `json:"y"`
}

// Download resolves the media record after claiming the output, then streams the selected view and returns its receipt.
func (view MediaFileView) Download(ctx context.Context, client *gramps.Client, ref, format string, claim func(fill func(io.Writer) error) error) (*MediaDownload, error) {
	var result *MediaDownload
	transfer := func(writer io.Writer) error {
		if writer == nil {
			return errors.New("output destination is required")
		}
		record, err := NewLookup(client).Find(ctx, Media, ref)
		if err != nil {
			return err
		}
		if view.Variant == "tile" {
			if _, err := EffectiveMapBounds(record); err != nil {
				return err
			}
		}
		response, err := DownloadMediaFile(ctx, client, view, record.Str("handle"), format, writer)
		if err != nil {
			return err
		}
		result = &MediaDownload{Handle: record.Str("handle"), GrampsID: record.Str("gramps_id"), Variant: view.Variant, MIME: response.MIME, Bytes: response.Bytes, Region: view.Region, Size: view.Size}
		if converted(format) {
			result.MediaSource = &MediaSource{MIME: response.SourceMIME, Bytes: response.SourceBytes}
		}
		if view.Variant == "tile" {
			result.MediaTile = &MediaTile{Z: view.Z, X: view.X, Y: view.Y}
		}
		return nil
	}
	err := claim(transfer)
	return result, err
}

// onWhite composites an image that has transparency onto white, since JPEG
// has no alpha and would show transparent pixels as black. The server keeps
// RGBA in AVIF renditions (api/image.py, save_image_buffer). An opaque image
// is returned as it is, without a copy.
func onWhite(img image.Image) image.Image {
	if opaque, ok := img.(interface{ Opaque() bool }); ok && opaque.Opaque() {
		return img
	}
	bounds := img.Bounds()
	flat := image.NewRGBA(bounds)
	draw.Draw(flat, bounds, image.White, image.Point{}, draw.Src)
	draw.Draw(flat, bounds, img, bounds.Min, draw.Over)
	return flat
}

// converted reports whether format is a local rendition of the server's bytes.
func converted(format string) bool { return format == "png" || format == "jpeg" }

// DownloadMediaFile streams native bytes, or converts a bounded server image
// to PNG or JPEG. The pinned API returns AVIF without content negotiation; conversion
// uses the returned image bytes, never the record's MIME or output filename.
func DownloadMediaFile(ctx context.Context, client *gramps.Client, view MediaFileView, handle, format string, output io.Writer) (MediaFileResult, error) {
	if err := ValidateMediaImageFormat(view, format); err != nil {
		return MediaFileResult{}, err
	}
	path, query, err := view.Path(handle)
	if err != nil {
		return MediaFileResult{}, err
	}
	var data renditionBuffer
	writer := output
	if converted(format) {
		writer = &data
	}
	response, err := client.Do(ctx, gramps.Request{Method: "GET", Path: path, Query: query, Into: writer})
	if err != nil {
		return MediaFileResult{}, err
	}
	result := MediaFileResult{Bytes: response.Size, SourceBytes: response.Size, MIME: response.Header.Get("Content-Type"), SourceMIME: response.Header.Get("Content-Type")}
	if !converted(format) {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return MediaFileResult{}, err
	}
	config, imageFormat, err := image.DecodeConfig(bytes.NewReader(data.Bytes()))
	if err != nil {
		return MediaFileResult{}, fmt.Errorf("decode preview dimensions: %w", err)
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > MaxRenditionPixels/config.Height {
		return MediaFileResult{}, fmt.Errorf("preview exceeds %d decoded pixels", MaxRenditionPixels)
	}
	var img image.Image
	if imageFormat == "avif" {
		img, err = avif.Decode(bytes.NewReader(data.Bytes()), avif.Options{FrameSizeLimit: MaxRenditionPixels})
	} else {
		img, _, err = image.Decode(bytes.NewReader(data.Bytes()))
	}
	if err != nil {
		return MediaFileResult{}, fmt.Errorf("decode preview: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return MediaFileResult{}, err
	}
	counted := &renditionWriter{Writer: output}
	result.MIME = "image/" + format
	if format == "jpeg" {
		err = jpeg.Encode(counted, onWhite(img), &jpeg.Options{Quality: JPEGQuality})
	} else {
		err = png.Encode(counted, img)
	}
	if err != nil {
		return MediaFileResult{}, fmt.Errorf("encode %s preview: %w", format, err)
	}
	result.Bytes = counted.bytes
	return result, nil
}

type renditionBuffer struct{ data bytes.Buffer }

func (b *renditionBuffer) Bytes() []byte { return b.data.Bytes() }

func (b *renditionBuffer) Write(p []byte) (int, error) {
	if len(p) > MaxRenditionBytes-b.data.Len() {
		return 0, fmt.Errorf("preview exceeds %d bytes for conversion", MaxRenditionBytes)
	}
	return b.data.Write(p)
}

type renditionWriter struct {
	io.Writer
	bytes int64
}

func (w *renditionWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.bytes += int64(n)
	return n, err
}
