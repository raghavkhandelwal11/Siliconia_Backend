package imaging

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gen2brain/webp"
	xdraw "golang.org/x/image/draw"
)

// Widths are the smaller WebP copies kept of every product and review photo
// (T9.4): thumbnails, cards, and the product page on phones. The web app picks
// one with srcset (lib/images.ts there must list the same widths).
var Widths = []int{160, 480, 960}

const webpQuality = 78

// Sizes makes a WebP copy of a stored image for each of Widths. A photo
// narrower than a width keeps its own size, never scaled up.
func Sizes(data []byte) (map[int][]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrBroken
	}
	out := map[int][]byte{}
	// Largest first, each made from the one before: much less work than
	// scaling the full photo three times, with no visible difference.
	for _, width := range slices.Backward(Widths) {
		w, h := src.Bounds().Dx(), src.Bounds().Dy()
		if w > width {
			w, h = width, max(1, h*width/w)
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		var b bytes.Buffer
		if err := webp.Encode(&b, dst, webp.Options{Quality: webpQuality, Method: 2}); err != nil {
			return nil, fmt.Errorf("imaging: webp %d: %w", width, err)
		}
		out[width] = b.Bytes()
		src = dst
	}
	return out, nil
}

// SizeKey names the copy of a stored image: products/a.jpg → products/a-480.webp.
func SizeKey(key string, width int) string {
	return strings.TrimSuffix(key, ".jpg") + "-" + strconv.Itoa(width) + ".webp"
}

var sizeKey = regexp.MustCompile(`^(.+)-(?:160|480|960)\.webp$`)

// OriginalKey is the image a copy was made from, if key names a copy.
func OriginalKey(key string) (string, bool) {
	m := sizeKey.FindStringSubmatch(key)
	if m == nil {
		return "", false
	}
	return m[1] + ".jpg", true
}
