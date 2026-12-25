//go:build cgo

package main

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"strconv"
	"strings"
)

// picture is what window id shows, whatever covers it, or the screen (0), as
// window.jpg, screen.png and so on have it. The JPEG of a screen is about a
// twentieth of the image(6), which matters when p9wm is on another machine.
func picture(id int, kind string) (string, error) {
	s, err := readImage(id)
	if err != nil {
		return "", err
	}
	im, err := decodeImage(s)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if kind == "png" {
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, im)
	} else {
		err = jpeg.Encode(&b, im, &jpeg.Options{Quality: 85})
	}
	return b.String(), err
}

// decodeImage reads the image(6) that readImage gives: x8r8g8b8 or
// a8r8g8b8, not compressed. What is transparent has black behind it.
func decodeImage(s string) (*image.RGBA, error) {
	bad := errors.New("picture: unknown image")
	if len(s) < 60 {
		return nil, bad
	}
	f := strings.Fields(s[:60])
	if len(f) != 5 || f[0] != "x8r8g8b8" && f[0] != "a8r8g8b8" {
		return nil, bad
	}
	var r [4]int
	for i := range r {
		r[i], _ = strconv.Atoi(f[1+i])
	}
	im, pix := image.NewRGBA(image.Rect(0, 0, r[2]-r[0], r[3]-r[1])), s[60:]
	if len(pix) < len(im.Pix) {
		return nil, bad
	}
	for i := 0; i < len(im.Pix); i += 4 {
		im.Pix[i], im.Pix[i+1], im.Pix[i+2], im.Pix[i+3] = pix[i+2], pix[i+1], pix[i], 255
	}
	return im, nil
}
