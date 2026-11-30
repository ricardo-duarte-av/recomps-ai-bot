package bot

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/buckket/go-blurhash"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/igdb"
)

func TestImageInfoAndBlurhash(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 30, 40))
	for y := range 40 {
		for x := range 30 {
			src.Set(x, y, color.RGBA{uint8(x * 8), uint8(y * 6), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}
	info, pixels := imageInfo(&igdb.Image{Data: buf.Bytes(), MimeType: "image/jpeg"})
	if info.Width != 30 || info.Height != 40 || info.Size != buf.Len() || pixels == nil {
		t.Fatalf("imageInfo = %+v, decoded %v", info, pixels != nil)
	}
	hash, err := blurhashOf(pixels)
	if err != nil {
		t.Fatal(err)
	}
	// Portrait pictures get more components vertically.
	if x, y, err := blurhash.Components(hash); err != nil || x != 3 || y != 4 {
		t.Errorf("blurhash %q has %dx%d components (%v), want 3x4", hash, x, y, err)
	}

	if info, pixels := imageInfo(&igdb.Image{Data: []byte("not an image"), MimeType: "image/jpeg"}); pixels != nil || info.Width != 0 {
		t.Errorf("undecodable image gave %+v", info)
	}
}
