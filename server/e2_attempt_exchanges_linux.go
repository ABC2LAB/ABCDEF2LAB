//go:build linux

package server

import (
	"errors"
	"log"
	"path/filepath"

	"github.com/Autumn-27/artex/e2proxy"
	"golang.org/x/sys/unix"
)

// productAttemptExchanges는 E2AttemptExchangesDir에 시도마다 파일 하나를 새로 만든다. 디렉터리는 0700, 파일은 0600으로 열고
// 링크를 따라가지 않으며 같은 시도 파일이 이미 있으면 덮지 않는다. 실패는 표시만 빠지므로 실행을 막지 않고 서버 로그에
// 사유만 남긴다(값은 남기지 않는다). protected는 값에 우리 보호 값이 있는지 본다.
func productAttemptExchanges(stateDir string, protected func(string) bool) e2proxy.AttemptExchangeObserver {
	dir := filepath.Join(stateDir, E2AttemptExchangesDir)
	return func(r e2proxy.Receipt, x e2proxy.AttemptExchange) {
		row, ok := e2AttemptExchangeRow(r, x, protected)
		if !ok {
			return
		}
		raw, ok := e2AttemptExchangeJSON(row)
		if !ok {
			log.Printf("[e2] 요청/응답 기록 실패: size")
			return
		}
		defer clear(raw)
		if err := unix.Mkdir(dir, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			log.Printf("[e2] 요청/응답 기록 실패: mkdir")
			return
		}
		dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			log.Printf("[e2] 요청/응답 기록 실패: open dir")
			return
		}
		defer unix.Close(dfd)
		var st unix.Stat_t
		if err := unix.Fstat(dfd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o777 != 0o700 {
			log.Printf("[e2] 요청/응답 기록 실패: dir mode")
			return
		}
		fd, err := unix.Openat(dfd, row.AttemptID+".json", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err != nil {
			log.Printf("[e2] 요청/응답 기록 실패: open")
			return
		}
		defer unix.Close(fd)
		if n, err := unix.Write(fd, raw); err != nil || n != len(raw) {
			log.Printf("[e2] 요청/응답 기록 실패: write")
		}
	}
}
