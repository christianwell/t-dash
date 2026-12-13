package main

import (
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

func TestFramebufferBlit(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.SetRGBA(0, 0, color.RGBA{R: 0x9a, G: 0xc7, B: 0x35, A: 0xff})
	img.SetRGBA(width-1, height-1, color.RGBA{R: 0xff, G: 0, B: 0x18, A: 0xff})

	for _, tc := range []struct {
		name             string
		pixelSize        int
		red, green, blue uint
		first, last      uint32
	}{
		{"RGB565", 2, 11, 5, 0, 0x9e26, 0xf803},
		{"XRGB8888", 4, 16, 8, 0, 0x9ac735, 0xff0018},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stride := width*tc.pixelSize + 8
			fb := &framebuffer{data: make([]byte, stride*height), stride: stride, bytesPerPixel: tc.pixelSize, red: tc.red, green: tc.green, blue: tc.blue}
			fb.blit(img)
			first := uint32(binary.LittleEndian.Uint16(fb.data))
			last := uint32(binary.LittleEndian.Uint16(fb.data[(height-1)*stride+(width-1)*tc.pixelSize:]))
			if tc.pixelSize == 4 {
				first = binary.LittleEndian.Uint32(fb.data)
				last = binary.LittleEndian.Uint32(fb.data[(height-1)*stride+(width-1)*tc.pixelSize:])
			}
			if first != tc.first || last != tc.last {
				t.Fatalf("unexpected pixels: got %#x, %#x; want %#x, %#x", first, last, tc.first, tc.last)
			}
			for _, b := range fb.data[width*tc.pixelSize : stride] {
				if b != 0 {
					t.Fatal("framebuffer padding was overwritten")
				}
			}
		})
	}
}
