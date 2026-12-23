//go:build !darwin || !cgo

package main

func dispatchNativeMacClick(px, py int)      {}
func dispatchNativeMacRightClick(px, py int) {}
func dispatchNativeMacMove(dx, dy int)       {}
func dispatchNativeMacScroll(dy int)         {}
func captureNativeMacScreen() []byte         { return nil }
func enableMacBlackout(enable bool)          {}
