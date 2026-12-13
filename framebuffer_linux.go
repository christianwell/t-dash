package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"syscall"
	"unsafe"
)

const fbGetVar = 0x4600
const fbGetFix = 0x4602

type framebuffer struct {
	file             *os.File
	data             []byte
	stride           int
	bytesPerPixel    int
	red, green, blue uint
}

func ioctl(fd uintptr, request uintptr, buffer []byte) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(unsafe.Pointer(&buffer[0])))
	if errno != 0 {
		return errno
	}
	return nil
}

func openFramebuffer(path string) (*framebuffer, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	opened := false
	defer func() {
		if !opened {
			f.Close()
		}
	}()
	variable := make([]byte, 160)
	fixed := make([]byte, 80)
	if err = ioctl(f.Fd(), fbGetVar, variable); err != nil {
		return nil, err
	}
	if err = ioctl(f.Fd(), fbGetFix, fixed); err != nil {
		return nil, err
	}
	u32 := func(b []byte, offset int) uint32 { return binary.LittleEndian.Uint32(b[offset:]) }
	x, y, vx, vy := u32(variable, 0), u32(variable, 4), u32(variable, 8), u32(variable, 12)
	depth := u32(variable, 24)
	if x != width || y != height || (depth != 16 && depth != 32) || u32(variable, 16) != 0 || u32(variable, 20) != 0 {
		return nil, fmt.Errorf("framebuffer requires 1920×1080, 16/32 bpp and zero pan offset; got %d×%d %d bpp", x, y, depth)
	}
	if vx < width || vy < height {
		return nil, errors.New("framebuffer virtual size is too small")
	}
	red, green, blue := u32(variable, 32), u32(variable, 44), u32(variable, 56)
	if depth == 16 && (red != 11 || green != 5 || blue != 0 || u32(variable, 36) != 5 || u32(variable, 48) != 6 || u32(variable, 60) != 5) ||
		depth == 32 && (u32(variable, 36) != 8 || u32(variable, 48) != 8 || u32(variable, 60) != 8 || red > 24 || green > 24 || blue > 24) {
		return nil, errors.New("unsupported framebuffer colour format")
	}
	// fb_fix_screeninfo contains an unsigned long address: subsequent fields
	// shift four bytes on the Pi's 32-bit ARM ABI versus a 64-bit desktop.
	lineOffset, memoryOffset := 48, 24
	if unsafe.Sizeof(uintptr(0)) == 4 {
		lineOffset, memoryOffset = 44, 20
	}
	stride := int(u32(fixed, lineOffset))
	bytesPerPixel := int(depth / 8)
	if stride < int(vx)*bytesPerPixel || stride*int(vy) > 64<<20 || stride*int(vy) > int(u32(fixed, memoryOffset)) {
		return nil, errors.New("invalid framebuffer stride or size")
	}
	data, mmapErr := syscall.Mmap(int(f.Fd()), 0, stride*int(vy), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if mmapErr != nil {
		return nil, mmapErr
	}
	opened = true
	return &framebuffer{f, data, stride, bytesPerPixel, uint(red), uint(green), uint(blue)}, nil
}

func (fb *framebuffer) close() {
	syscall.Munmap(fb.data)
	fb.file.Close()
}

func (fb *framebuffer) blit(img *image.RGBA) {
	for y := 0; y < height; y++ {
		src := img.Pix[y*img.Stride:]
		dst := fb.data[y*fb.stride:]
		for x := 0; x < width; x++ {
			i := x * 4
			if fb.bytesPerPixel == 2 {
				pixel := uint16(src[i]>>3)<<fb.red | uint16(src[i+1]>>2)<<fb.green | uint16(src[i+2]>>3)<<fb.blue
				binary.LittleEndian.PutUint16(dst[x*2:], pixel)
				continue
			}
			pixel := uint32(src[i])<<fb.red | uint32(src[i+1])<<fb.green | uint32(src[i+2])<<fb.blue
			binary.LittleEndian.PutUint32(dst[x*4:], pixel)
		}
	}
}
