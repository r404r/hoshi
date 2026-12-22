//go:build !windows

package kkp

import "os"

func Detect(in, out *os.File) *Session { return nil }
