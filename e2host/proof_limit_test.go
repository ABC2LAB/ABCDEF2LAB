package e2host

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/transmit"
)

// 실행 요청 수 N=800 회차의 근거 상한(N + E③ 확정 단계 최대치 72, 서버 e2HTTPProofLimit)이다.
const largeRunProofLimit = 800 + 72

// attemptEvents는 k번째 송신 시도(1부터)의 intent·result 짝이다. 시도마다 호출·시도 ID가 다르다.
func attemptEvents(scope transmit.Scope, k int) (e2proxy.Event, e2proxy.Event) {
	intent, result := hostSentEvents(scope)
	for _, e := range []*e2proxy.Event{&intent, &result} {
		e.IntentID, e.CallRef, e.AttemptID, e.Sequence = int64(k), fmt.Sprintf("call-%d", k), fmt.Sprintf("%032x", k), uint64(k)
	}
	intent.Index, result.Index = uint64(2*k-1), uint64(2*k)
	return intent, result
}

func serveLargeTestHost(t *testing.T, host *Host) (string, context.Context, chan struct{}) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.AcceptUnix()
		if err == nil {
			host.serveConn(ctx, conn, uint32(os.Geteuid()))
		}
	}()
	return path, ctx, done
}

// N=800 회차 상한으로 연 실행: 128(예전 상한)을 넘는 근거를 내주고 봉인하면, 한 줄(32 KiB)에 다 들지 않는 결과를 클라이언트가
// 나눠 받아 모두 "포함"으로 받는다. 상한은 실행을 열 때 넘긴 값이고 Host 볼륨 기록에도 남는다.
//
// 기본은 근거 400개(4쪽, 결과 JSON 약 40 KB)다. 실제 Host 기록은 사건마다 저널 전체를 다시 검증해 850개(사건 1700)면 이 시험만 1분쯤 걸린다.
// ARTEX_E2HOST_LARGE_PROOFS=850으로 N=800 회차 크기(850개)를 돌린다(2026-12-04 로컬 63.8초 통과).
func TestClientSealLargeRunPagedChecks(t *testing.T) {
	issued := 400
	if raw := os.Getenv("ARTEX_E2HOST_LARGE_PROOFS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > largeRunProofLimit {
			t.Fatal("ARTEX_E2HOST_LARGE_PROOFS", raw)
		}
		issued = n
	}
	host, pool, scope := fixture(t)
	path, ctx, done := serveLargeTestHost(t, host)
	client, err := OpenClient(ctx, path, scope, "revision-host", largeRunProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	var want []SealCheck
	for k := 1; k <= issued; k++ {
		intent, result := attemptEvents(scope, k)
		if client.Record(ctx, intent) != nil || client.Record(ctx, result) != nil {
			t.Fatal("기록", k)
		}
		v, err := client.ObservedAt(ctx, ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence})
		if err != nil {
			t.Fatal("근거", k, err)
		}
		want = append(want, SealCheck{Sequence: v.Checkpoint.Sequence, MAC: v.Checkpoint.MAC, Included: true})
	}
	if len(want)*len(`{"sequence":1700,"mac":"`+fmt.Sprintf("%064x", 0)+`","included":true},`) <= maxMessage {
		t.Fatal("시험이 한 줄 상한을 넘지 않음")
	}
	result, err := client.SealChecked(ctx)
	if err != nil || result == nil {
		t.Fatal("봉인 결과", err)
	}
	phase, head := storedHead(t, pool, scope.RunRef)
	if phase != e2checkpoint.Sealed || result.Head != head || result.Limit != largeRunProofLimit || len(result.Checks) != issued {
		t.Fatalf("봉인 결과 머리: %s limit=%d checks=%d", phase, result.Limit, len(result.Checks))
	}
	for i := range want {
		if result.Checks[i] != want[i] {
			t.Fatalf("결과 %d: %+v want %+v", i, result.Checks[i], want[i])
		}
	}
	<-done
	digest := sha256.Sum256([]byte(scope.RunRef))
	_, recorded := readSealRecord(t, filepath.Join(host.root, hex.EncodeToString(digest[:])))
	if recorded.Limit != largeRunProofLimit || len(recorded.Checks) != issued {
		t.Fatalf("Host 볼륨 기록: limit=%d checks=%d", recorded.Limit, len(recorded.Checks))
	}
}

// 상한에 닿으면 그 실행의 새 근거는 ErrProofLimit이고 목록은 상한을 넘지 않는다(상한은 실행마다 받은 값).
func TestHostProofLimitIsPerRun(t *testing.T) {
	host, _, scope := fixture(t)
	const limit = 3
	// 상한 밖 값으로는 실행을 열지 않고(볼륨에 실행 디렉터리도 만들지 않음) 같은 실행을 바른 상한으로 다시 열 수 있다.
	for _, bad := range []int{0, -1, MaxProofLimit + 1} {
		if _, err := host.Open(t.Context(), scope, "revision-host", bad); !errors.Is(err, ErrUnavailable) {
			t.Fatal("상한 밖으로 실행을 엶", bad, err)
		}
	}
	session, err := host.Open(t.Context(), scope, "revision-host", limit)
	if err != nil {
		t.Fatal(err)
	}
	for k := 1; k <= limit+1; k++ {
		intent, result := attemptEvents(scope, k)
		if session.Record(t.Context(), intent) != nil || session.Record(t.Context(), result) != nil {
			t.Fatal("기록", k)
		}
		_, err := session.ObservedAt(t.Context(), ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence})
		if k <= limit && err != nil || k > limit && !errors.Is(err, ErrProofLimit) {
			t.Fatal("근거", k, err)
		}
	}
	issued, got, err := readIssued(session.run.directory)
	if err != nil || got != limit || len(issued) != limit {
		t.Fatal("발급 목록", got, len(issued), err)
	}
}

// 큰 목록(128 넘음)도 연결이 끊긴 뒤 다시 뜬 Host가 발급 목록과 그 상한으로 interrupted 마감 대조를 한다. 덧붙이다 끊긴 끝
// 줄은 내주지 않은 근거라 버린다.
func TestHostInterruptedRecoveryReadsLargeIssuedLog(t *testing.T) {
	host, pool, scope := fixture(t)
	session, err := host.Open(t.Context(), scope, "revision-host", largeRunProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	const issued = 200
	for k := 1; k <= issued; k++ {
		intent, result := attemptEvents(scope, k)
		if session.Record(t.Context(), intent) != nil || session.Record(t.Context(), result) != nil {
			t.Fatal("기록", k)
		}
		if _, err := session.ObservedAt(t.Context(), ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}); err != nil {
			t.Fatal("근거", k, err)
		}
	}
	directory := session.run.directory
	// 덧붙이다 끊긴 끝 줄(줄바꿈 없음).
	torn, err := json.Marshal(session.run.issued[0])
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(filepath.Join(directory, issuedLogFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(torn[:len(torn)/2]); err != nil || file.Close() != nil {
		t.Fatal(err)
	}
	_ = session.Abort()
	restarted, err := New(pool, host.epoch, host.keyRef, host.key, host.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.RecoverDisconnectedHeads(t.Context()); err != nil {
		t.Fatal("복구", err)
	}
	phase, head := storedHead(t, pool, scope.RunRef)
	_, recorded := readSealRecord(t, directory)
	if phase != e2checkpoint.Interrupted || recorded.Phase != e2checkpoint.Interrupted || recorded.Head != head ||
		recorded.Limit != largeRunProofLimit || len(recorded.Checks) != issued {
		t.Fatalf("interrupted 기록: %s limit=%d checks=%d", phase, recorded.Limit, len(recorded.Checks))
	}
	for i, c := range recorded.Checks {
		if !c.Included {
			t.Fatal("내준 근거가 포함 실패", i)
		}
	}
}

// 발급 목록 읽기: v2 끝 줄 끊김만 버리고, 가운데 손상·중복·상한 초과·판 다름은 읽지 않는다. 예전 v1 목록(전체 다시 쓰기,
// 128 이하)은 상한 128로 그대로 읽는다.
func TestReadIssuedLogFormats(t *testing.T) {
	checkpoint := func(seq uint64) e2proxy.JournalCheckpoint {
		return e2proxy.JournalCheckpoint{Version: e2proxy.JournalVersionV3, JournalID: "journal", Sequence: seq, MAC: fmt.Sprintf("%064x", seq),
			Scope: transmit.Scope{RunRef: "run", TaskRef: "task", CaseRef: "case", ResetRef: "reset", PolicyRef: "policy"}}
	}
	line := func(v any) string {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(data) + "\n"
	}
	header := line(issuedLogHeader{Version: issuedLogVersion, Limit: 3})
	write := func(name, content string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	one, two := line(checkpoint(1)), line(checkpoint(2))
	for name, tc := range map[string]struct {
		content string
		want    int
		ok      bool
	}{
		"header only":     {header, 0, true},
		"two":             {header + one + two, 2, true},
		"torn tail":       {header + one + two[:20], 1, true},
		"torn middle":     {header + one[:20] + "\n" + two, 0, false},
		"duplicate":       {header + one + one, 0, false},
		"over limit":      {header + one + two + line(checkpoint(3)) + line(checkpoint(4)), 0, false},
		"limit over max":  {line(issuedLogHeader{Version: issuedLogVersion, Limit: MaxProofLimit + 1}), 0, false},
		"zero limit":      {line(issuedLogHeader{Version: issuedLogVersion}), 0, false},
		"other version":   {line(issuedLogHeader{Version: issuedVersion, Limit: 3}), 0, false},
		"torn header":     {header[:10], 0, false},
		"unknown field":   {header + `{"sequence":1,"extra":1}` + "\n", 0, false},
		"empty":           {"", 0, false},
		"header no limit": {`{"version":"` + issuedLogVersion + `"}` + "\n", 0, false},
	} {
		got, limit, err := readIssued(write(issuedLogFile, tc.content))
		if tc.ok != (err == nil) || tc.ok && (len(got) != tc.want || limit != 3) {
			t.Fatalf("%s: %d %d %v", name, len(got), limit, err)
		}
	}
	legacy := make([]e2proxy.JournalCheckpoint, legacyProofLimit)
	for i := range legacy {
		legacy[i] = checkpoint(uint64(i + 1))
	}
	data, err := json.Marshal(issuedRecord{Version: issuedVersion, Checkpoints: legacy})
	if err != nil {
		t.Fatal(err)
	}
	if got, limit, err := readIssued(write(issuedFile+".json", string(data))); err != nil || len(got) != legacyProofLimit || limit != legacyProofLimit {
		t.Fatal("예전 v1 목록", len(got), limit, err)
	}
	data, err = json.Marshal(issuedRecord{Version: issuedVersion, Checkpoints: append(legacy, checkpoint(999))})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := readIssued(write(issuedFile+".json", string(data))); err == nil {
		t.Fatal("128을 넘는 v1 목록을 읽음")
	}
	if got, limit, err := readIssued(t.TempDir()); err != nil || got != nil || limit != legacyProofLimit {
		t.Fatal("목록 없는 예전 실행", got, limit, err)
	}
}

// 클라이언트 나눠 받기(N=800 회차 크기 850개): Host가 봉인 머리와 쪽을 주면 모두 모아 받는다. 쪽 모양이 틀리거나 도중에
// 끊기면 봉인 ACK는 받았으므로 봉인 성공·결과 없음(봉인 미확인)이다.
func TestClientSealChecksPaging(t *testing.T) {
	scope := transmit.Scope{TaskRef: "task-test", RunRef: "run-test", CaseRef: "case-test", ResetRef: "reset-test", PolicyRef: "policy-test"}
	head := e2proxy.JournalCheckpoint{Version: e2proxy.JournalVersionV3, JournalID: "journal-test", Sequence: 1700, MAC: fmt.Sprintf("%064x", 1700), Scope: scope}
	const count = 850
	checks := make([]SealCheck, count)
	for i := range checks {
		checks[i] = SealCheck{Sequence: uint64(2 * (i + 1)), MAC: fmt.Sprintf("%064x", i+1), Included: i%7 != 0}
	}
	for name, tc := range map[string]struct {
		page func(offset int) ([]SealCheck, bool)
		ok   bool
	}{
		"all pages": {func(offset int) ([]SealCheck, bool) { return checks[offset:min(offset+sealCheckPage, count)], true }, true},
		"short page": {func(offset int) ([]SealCheck, bool) {
			return checks[offset:min(offset+sealCheckPage-1, count)], true
		}, false},
		"long page": {func(offset int) ([]SealCheck, bool) {
			return checks[offset:min(offset+sealCheckPage+1, count)], true
		}, false},
		"bad check": {func(offset int) ([]SealCheck, bool) {
			page := append([]SealCheck(nil), checks[offset:min(offset+sealCheckPage, count)]...)
			if offset == 3*sealCheckPage {
				page[5].MAC = "x"
			}
			return page, true
		}, false},
		"included after head": {func(offset int) ([]SealCheck, bool) {
			page := append([]SealCheck(nil), checks[offset:min(offset+sealCheckPage, count)]...)
			if offset == 0 {
				page[0] = SealCheck{Sequence: head.Sequence + 1, MAC: page[0].MAC, Included: true}
			}
			return page, true
		}, false},
		"closed midway": {func(offset int) ([]SealCheck, bool) {
			return checks[offset:min(offset+sealCheckPage, count)], offset < 4*sealCheckPage
		}, false},
		// 봉인 머리의 상한이 이 실행을 연 상한과 다르면 봉인 응답 자체가 틀렸다(아래 summaryLimit).
		"other limit": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit.sock")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			var offsets []int
			summaryLimit := largeRunProofLimit
			if tc.page == nil {
				summaryLimit = largeRunProofLimit + 1
			}
			served := make(chan struct{})
			go func() {
				defer close(served)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				reader := bufio.NewReader(conn)
				var request message
				if decodeLine(reader, &request) != nil || request.ProofLimit != largeRunProofLimit || json.NewEncoder(conn).Encode(reply{OK: true}) != nil {
					return
				}
				if decodeLine(reader, &request) != nil || request.Operation != "seal" ||
					json.NewEncoder(conn).Encode(reply{OK: true, Seal: &SealSummary{Phase: e2checkpoint.Sealed, Head: head, Limit: summaryLimit, Count: count}}) != nil {
					return
				}
				for decodeLine(reader, &request) == nil && request.Operation == "seal_checks" {
					offsets = append(offsets, request.Offset)
					if tc.page == nil {
						return
					}
					page, keep := tc.page(request.Offset)
					if !keep || json.NewEncoder(conn).Encode(reply{OK: true, SealChecks: page}) != nil {
						return
					}
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, err := OpenClient(ctx, path, scope, "revision-test", largeRunProofLimit)
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.SealChecked(ctx)
			<-served
			if tc.page == nil {
				// 상한이 다른 봉인 머리는 계약 밖 응답이라 봉인 ACK가 아니다(결과 불명). 쪽은 받지 않는다.
				if err == nil || result != nil || len(offsets) != 0 {
					t.Fatal("상한이 다른 봉인 머리를 받음", err, offsets)
				}
				return
			}
			if err != nil {
				t.Fatal("봉인 ACK를 받았는데 봉인 실패", err)
			}
			if !tc.ok {
				if result != nil {
					t.Fatal("틀린 쪽을 결과로 받음")
				}
				return
			}
			if result == nil || result.Head != head || result.Limit != largeRunProofLimit || len(result.Checks) != count {
				t.Fatalf("결과: %+v", result)
			}
			for i := range checks {
				if result.Checks[i] != checks[i] {
					t.Fatal("결과 순서·내용", i)
				}
			}
			want := []int{}
			for offset := 0; offset < count; offset += sealCheckPage {
				want = append(want, offset)
			}
			if fmt.Sprint(offsets) != fmt.Sprint(want) {
				t.Fatal("쪽 요청", offsets)
			}
		})
	}
}

// 쪽 하나는 IPC 한 줄 상한 안에 든다(가장 긴 순번·포함 표시).
func TestSealCheckPageFitsOneMessage(t *testing.T) {
	page := make([]SealCheck, sealCheckPage)
	for i := range page {
		page[i] = SealCheck{Sequence: 1 << 62, MAC: fmt.Sprintf("%064x", i), Included: false}
	}
	data, err := json.Marshal(reply{OK: true, SealChecks: page})
	if err != nil || len(data)+1 > maxMessage {
		t.Fatal("쪽이 한 줄 상한을 넘음", len(data), err)
	}
}
