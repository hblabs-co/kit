package encode

import (
	"bytes"
	"encoding/binary"
	"image"

	"github.com/gen2brain/h265/heic"
)

// deepHEICCost weighs the pixels of a HEIC above 8 bits against
// Limits.MaxPixels: the decoder hands those back as NRGBA64 (8 bytes a
// pixel) instead of the YCbCr planes (1.5 bytes) an 8-bit photo stays
// in, so a 10-bit 12 MP file costs what a 48 MP 8-bit one does.
const deepHEICCost = 4

// decodeHEIC decodes a HEIC (github.com/gen2brain/h265, pure Go) without
// applying irot/imir (heifOrientation does that on the master): the
// decoder's own rotation would convert the full-size image to NRGBA.
// An 8-bit photo comes back as its YCbCr planes, which image.YCbCr reads
// as full-range BT.601, what iPhones write; any other matrix or range is
// decoded to RGB by the library instead.
func decodeHEIC(raw []byte, lim Limits) (image.Image, error) {
	opt := heic.Options{ToYCbCr: true}
	if lim.MaxPixels > 0 {
		// The coded area a grid or tile may allocate (coding blocks round
		// the declared size up a little).
		opt.FrameSizeLimit = lim.MaxPixels + lim.MaxPixels/4
	}
	img, ci, err := heic.DecodeColor(bytes.NewReader(raw), opt)
	if err != nil {
		return nil, err
	}
	switch img.(type) {
	case *image.YCbCr, *image.NYCbCrA, *image.Gray:
		if !ci.FullRange || (ci.Matrix != 2 && ci.Matrix != 5 && ci.Matrix != 6) {
			img = nil
			opt.ToYCbCr = false
			return heic.Decode(bytes.NewReader(raw), opt)
		}
	}
	return img, nil
}

// heifOrientation returns the primary image's irot/imir properties as
// the EXIF orientation (1..8) Orient applies; 1 when it has none or the
// file cannot be read. HEIF readers apply irot/imir and ignore the EXIF
// tag (an iPhone writes both, in agreement).
func heifOrientation(raw []byte) int {
	meta := box(raw, "meta")
	if len(meta) < 4 {
		return 1
	}
	meta = meta[4:] // full box: version, flags
	pitm := box(meta, "pitm")
	iprp := box(meta, "iprp")
	ipco, ipma := box(iprp, "ipco"), box(iprp, "ipma")
	if len(pitm) < 6 || ipco == nil || len(ipma) < 8 {
		return 1
	}
	primary := uint32(binary.BigEndian.Uint16(pitm[4:]))
	if pitm[0] != 0 {
		if len(pitm) < 8 {
			return 1
		}
		primary = binary.BigEndian.Uint32(pitm[4:])
	}

	// The property boxes in ipco, indexed from 1.
	var props [][2][]byte // type, payload
	eachBox(ipco, func(typ string, body []byte) bool {
		props = append(props, [2][]byte{[]byte(typ), body})
		return true
	})

	version, wide := ipma[0], ipma[3]&1 != 0
	n := int(binary.BigEndian.Uint32(ipma[4:]))
	p := ipma[8:]
	angle, axis := 0, -1
	for range n {
		var id uint32
		if version < 1 {
			if len(p) < 3 {
				return 1
			}
			id, p = uint32(binary.BigEndian.Uint16(p)), p[2:]
		} else {
			if len(p) < 5 {
				return 1
			}
			id, p = binary.BigEndian.Uint32(p), p[4:]
		}
		count := int(p[0])
		p = p[1:]
		for range count {
			var idx int
			if wide {
				if len(p) < 2 {
					return 1
				}
				idx, p = int(binary.BigEndian.Uint16(p)&0x7fff), p[2:]
			} else {
				if len(p) < 1 {
					return 1
				}
				idx, p = int(p[0]&0x7f), p[1:]
			}
			if id != primary || idx < 1 || idx > len(props) || len(props[idx-1][1]) < 1 {
				continue
			}
			switch v := props[idx-1][1][0]; string(props[idx-1][0]) {
			case "irot":
				angle = int(v & 3)
			case "imir":
				axis = int(v & 1)
			}
		}
	}
	// irot turns anti-clockwise by quarter turns, then imir mirrors:
	// axis 0 flips top and bottom, axis 1 left and right (as libheif and
	// gen2brain/h265 read it).
	return [4][3]int{
		{1, 4, 2},
		{8, 5, 7},
		{3, 2, 4},
		{6, 7, 5},
	}[angle][axis+1]
}

// box returns the payload of the first box of type typ in b (nil when
// there is none).
func box(b []byte, typ string) []byte {
	var out []byte
	eachBox(b, func(t string, body []byte) bool {
		if t == typ {
			out = body
			return false
		}
		return true
	})
	return out
}

// eachBox calls fn with the type and payload of each ISO BMFF box in b,
// until fn returns false or the boxes run out (or stop making sense).
func eachBox(b []byte, fn func(typ string, body []byte) bool) {
	for len(b) >= 8 {
		size, hdr := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		switch size {
		case 0: // to the end
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return
			}
			size, hdr = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < hdr || size > uint64(len(b)) {
			return
		}
		if !fn(string(b[4:8]), b[hdr:size]) {
			return
		}
		b = b[size:]
	}
}
