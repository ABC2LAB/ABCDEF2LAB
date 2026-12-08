//go:build linux

package main

import (
	"errors"

	"golang.org/x/sys/unix"
)

// publishOutput는 최종 이름이 검사 뒤 생겨도 기존 결과를 덮어쓰지 않는다.
func publishOutput(work, target string) error {
	if _, err := checkOutputDir(target); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, work, unix.AT_FDCWD, target, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return failure("output_exists")
		}
		return failure("output_failed")
	}
	return nil
}
