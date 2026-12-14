//go:build !linux

package main

import "os/exec"

func isolateProcess(_ *exec.Cmd) {}
