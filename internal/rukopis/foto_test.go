package rukopis

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// jpegSOrientaci makes a w×h JPEG, red in the top-left corner, with an EXIF
// orientation tag (0 = no EXIF).
func jpegSOrientaci(t *testing.T, w, h, orientace int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.White)
		}
	}
	for y := 0; y < h/4; y++ {
		for x := 0; x < w/4; x++ {
			img.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if orientace == 0 {
		return data
	}
	// TIFF header (little endian), one IFD entry: 0x0112 SHORT 1 = orientace.
	tiff := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, byte(orientace), 0, 0, 0, 0, 0, 0, 0}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(app1[2:], uint16(len(seg)+2))
	out := append([]byte{0xFF, 0xD8}, app1...)
	out = append(out, seg...)
	return append(out, data[2:]...)
}

func cervena(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xC000 && g < 0x6000 && b < 0x6000
}

func TestPripravFotoMalaBezZmeny(t *testing.T) {
	data := jpegSOrientaci(t, 100, 140, 0)
	out, typ, err := PripravFoto(data)
	if err != nil || typ != "image/jpeg" || !bytes.Equal(out, data) {
		t.Fatalf("small upright photo should pass as is (%v, %s)", err, typ)
	}
}

func TestPripravFotoOtociAZmensi(t *testing.T) {
	// A phone portrait shot stored landscape with orientation 6.
	data := jpegSOrientaci(t, 4400, 3000, 6)
	if o := exifOrientace(data); o != 6 {
		t.Fatalf("orientation %d", o)
	}
	out, _, err := PripravFoto(data)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() > maxStrana || b.Dy() > maxStrana || b.Dx() >= b.Dy() {
		t.Fatalf("want portrait within %d px, got %dx%d", maxStrana, b.Dx(), b.Dy())
	}
	// Rotating right moves the top-left corner to the top-right.
	if !cervena(img.At(b.Max.X-5, 5)) || cervena(img.At(5, 5)) {
		t.Error("red corner not where a right rotation puts it")
	}
}

func TestPripravFotoFormat(t *testing.T) {
	if _, _, err := PripravFoto([]byte("....ftypheic")); !errors.Is(err, ErrFormat) {
		t.Fatalf("HEIC: want ErrFormat, got %v", err)
	}
}
