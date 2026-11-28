package rukopis

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // decode PNG uploads
	"net/http"
)

const (
	// Vision models scale images down to about this size anyway, so a bigger
	// photo only costs upload time (and some providers reject over 5 MB).
	maxStrana = 2000
	maxBajtu  = 3 << 20
)

// ErrFormat is returned for an upload that is not a JPEG or PNG photo (HEIC from
// an iPhone must be converted first; the browser does it when drawn on a canvas).
var ErrFormat = errors.New("photo must be JPEG or PNG")

// PripravFoto checks the upload and, when it is large, turns it upright by its
// EXIF orientation and shrinks it. It returns the bytes to send and their media type.
func PripravFoto(data []byte) ([]byte, string, error) {
	typ := http.DetectContentType(data)
	if typ != "image/jpeg" && typ != "image/png" {
		return nil, "", fmt.Errorf("%w (got %s)", ErrFormat, typ)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrFormat, err)
	}
	orientace := 1
	if typ == "image/jpeg" {
		orientace = exifOrientace(data)
	}
	if len(data) <= maxBajtu && max(cfg.Width, cfg.Height) <= maxStrana && orientace == 1 {
		return data, typ, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrFormat, err)
	}
	img = zmensi(otoc(img, orientace), maxStrana)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}); err != nil {
		return nil, "", err
	}
	return out.Bytes(), "image/jpeg", nil
}

// zmensi shrinks by a whole factor, averaging each block of pixels, which keeps
// thin pen strokes readable better than picking every n-th pixel.
func zmensi(src image.Image, maxStrana int) image.Image {
	b := src.Bounds()
	f := (max(b.Dx(), b.Dy()) + maxStrana - 1) / maxStrana
	if f <= 1 {
		return src
	}
	w, h := b.Dx()/f, b.Dy()/f
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	n := uint32(f * f)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl uint32
			for dy := 0; dy < f; dy++ {
				for dx := 0; dx < f; dx++ {
					cr, cg, cb, _ := src.At(b.Min.X+x*f+dx, b.Min.Y+y*f+dy).RGBA()
					r, g, bl = r+cr, g+cg, bl+cb
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = uint8(r/n>>8), uint8(g/n>>8), uint8(bl/n>>8), 255
		}
	}
	return dst
}

// otoc applies the EXIF orientations a phone writes (3 = upside down,
// 6 = rotate right, 8 = rotate left). Mirrored ones are left as they are.
func otoc(src image.Image, orientace int) image.Image {
	if orientace != 3 && orientace != 6 && orientace != 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.RGBA
	if orientace == 3 {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			switch orientace {
			case 3:
				dst.Set(w-1-x, h-1-y, c)
			case 6:
				dst.Set(h-1-y, x, c)
			case 8:
				dst.Set(y, w-1-x, c)
			}
		}
	}
	return dst
}

// exifOrientace reads the orientation tag from a JPEG's APP1 Exif segment; 1 when absent.
func exifOrientace(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) && data[i] == 0xFF {
		marker := data[i+1]
		delka := int(binary.BigEndian.Uint16(data[i+2:]))
		if marker == 0xDA || i+2+delka > len(data) { // start of scan: no more metadata
			return 1
		}
		seg := data[i+4 : i+2+delka]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return orientaceTIFF(seg[6:])
		}
		i += 2 + delka
	}
	return 1
}

func orientaceTIFF(t []byte) int {
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[ifd:]))
	for j := 0; j < n; j++ {
		e := ifd + 2 + 12*j
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			return int(bo.Uint16(t[e+8:]))
		}
	}
	return 1
}
