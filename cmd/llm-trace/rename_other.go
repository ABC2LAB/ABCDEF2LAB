//go:build !linux

package main

import "os"

func publishOutput(work, target string) error {
	if _, err := checkOutputDir(target); err != nil {
		return err
	}
	if err := os.Rename(work, target); err != nil {
		return failure("output_failed")
	}
	return nil
}
