package imaging

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

// photo is a smooth, busy picture, closer to a real photo than a flat colour.
func photo(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), uint8((x*y/97 + x/3) % 256), 255})
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: Quality})
	return b.Bytes()
}

func TestSizes(t *testing.T) {
	src := photo(1600, 1200)
	start := time.Now()
	got, err := Sizes(src)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("original %d KB, 160: %d KB, 480: %d KB, 960: %d KB in %v", len(src)>>10, len(got[160])>>10, len(got[480])>>10, len(got[960])>>10, time.Since(start))
	for _, w := range Widths {
		c, err := webp.DecodeConfig(bytes.NewReader(got[w]))
		if err != nil || c.Width != w || c.Height != w*3/4 {
			t.Errorf("%d: %dx%d %v", w, c.Width, c.Height, err)
		}
	}
	if len(got[480])*3 > len(src) {
		t.Errorf("a card photo is %d bytes, original %d", len(got[480]), len(src))
	}
	small, err := Sizes(photo(500, 400))
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := webp.DecodeConfig(bytes.NewReader(small[960])); c.Width != 500 {
		t.Errorf("a small photo was scaled up to %d", c.Width)
	}
	if _, err := Sizes([]byte("no")); err != ErrBroken {
		t.Errorf("broken image: %v", err)
	}
}

func TestSizeKeys(t *testing.T) {
	k := SizeKey("products/2026/12/a-b.jpg", 480)
	if k != "products/2026/12/a-b-480.webp" {
		t.Fatal(k)
	}
	if o, ok := OriginalKey(k); !ok || o != "products/2026/12/a-b.jpg" {
		t.Fatal(o, ok)
	}
	for _, not := range []string{"products/a.jpg", "products/a-481.webp", "products/a.webp"} {
		if _, ok := OriginalKey(not); ok {
			t.Errorf("%s is not a copy", not)
		}
	}
}
