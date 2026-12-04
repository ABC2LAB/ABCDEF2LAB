package e2proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
)

// v3 저널 하나를 만들고 순번별 체크포인트(0 = 헤더)와 바이트를 돌려준다.
func inclusionsJournal(t *testing.T, events int) ([]JournalCheckpoint, []byte) {
	t.Helper()
	w := newJournalTestWriter()
	event := journalV3Event()
	j, err := newJournalWithHeader(w, journalTestKey, journalHeader{
		Version: JournalVersionV3, Scope: event.Scope, KeyRef: "fixture-key", CreatedAt: event.At,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	heads := []JournalCheckpoint{j.Checkpoint()}
	for i := 1; i <= events; i++ {
		e := event
		e.Index, e.Sequence = uint64(i), uint64(i)
		if err := j.Record(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		heads = append(heads, j.Checkpoint())
	}
	return heads, w.bytes()
}

// 줄 k개를 읽은 뒤 문맥을 취소하는 입력이다(검증이 중간에 한도·문맥 오류로 끝나는 경우).
type cancelAfterLines struct {
	data   []byte
	lines  int
	cancel context.CancelFunc
	seen   int
	offset int
}

func (r *cancelAfterLines) Read(p []byte) (int, error) {
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	// 한 번에 한 줄씩 내어 취소 시점이 줄 경계가 되게 한다.
	end := bytes.IndexByte(r.data[r.offset:], '\n')
	if end < 0 {
		end = len(r.data) - r.offset
	} else {
		end++
	}
	n := copy(p, r.data[r.offset:r.offset+end])
	r.offset += n
	if n == end {
		r.seen++
		if r.seen == r.lines {
			r.cancel()
		}
	}
	return n, nil
}

type inclusionsInput func() (context.Context, io.Reader)

// 같은 입력으로 근거마다 VerifyJournalV3Extension을 따로 돌린 결과(예전 봉인 확인)와 한 번 훑기 결과를 대조한다.
func assertInclusionsMatchExtension(t *testing.T, name string, input inclusionsInput, priors []JournalCheckpoint, head JournalCheckpoint) {
	t.Helper()
	want := make([]bool, len(priors))
	var wantErr error
	for i, prior := range priors {
		ctx, r := input()
		_, err := VerifyJournalV3Extension(ctx, r, journalTestKey, prior, head)
		switch {
		case err == nil:
			want[i] = true
		case errors.Is(err, ErrJournalIntegrity):
		default:
			if wantErr == nil {
				wantErr = err
			}
		}
	}
	ctx, r := input()
	got, err := VerifyJournalV3Inclusions(ctx, r, journalTestKey, priors, head)
	if wantErr != nil {
		if err == nil || got != nil {
			t.Fatalf("%s: separate checks failed with %v, single pass got %v %v", name, wantErr, got, err)
		}
		return
	}
	if err != nil || len(got) != len(want) {
		t.Fatalf("%s: single pass error %v", name, err)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: prior %d (seq %d) included %t, separate check %t", name, i, priors[i].Sequence, got[i], want[i])
		}
	}
}

func TestVerifyJournalV3InclusionsMatchesSeparateExtensionChecks(t *testing.T) {
	heads, data := inclusionsJournal(t, 40)
	head := heads[len(heads)-1]
	cut := bytes.Index(data, []byte("\n"))
	for range 20 {
		cut = cut + 1 + bytes.IndexByte(data[cut+1:], '\n')
	}
	truncated := data[:cut+1] // 헤더 + 사건 20개(되감긴 저널)
	// 사건 25번 행의 MAC 글자 하나를 바꾼 저널(그 행부터 무결성 실패).
	lines := bytes.SplitAfter(data, []byte("\n"))
	corrupt := bytes.Clone(data)
	{
		offset := 0
		for _, l := range lines[:25] {
			offset += len(l)
		}
		at := offset + bytes.LastIndex(lines[25], []byte(`"mac":"`)) + len(`"mac":"`)
		if corrupt[at] == 'a' {
			corrupt[at] = 'b'
		} else {
			corrupt[at] = 'a'
		}
	}
	plain := func(b []byte) inclusionsInput {
		return func() (context.Context, io.Reader) { return t.Context(), bytes.NewReader(b) }
	}
	canceled := func(b []byte, after int) inclusionsInput {
		return func() (context.Context, io.Reader) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			return ctx, &cancelAfterLines{data: b, lines: after, cancel: cancel}
		}
	}
	inputs := []struct {
		name  string
		input inclusionsInput
		head  JournalCheckpoint
	}{
		{"full", plain(data), head},
		{"rolled-back", plain(truncated), head},
		{"rolled-back-to-own-head", plain(truncated), heads[20]},
		{"corrupt-line", plain(corrupt), head},
		{"canceled-mid", canceled(data, 12), head},
		{"canceled-at-header", canceled(data, 1), head},
		{"canceled-corrupt", canceled(corrupt, 30), head},
	}
	rng := rand.New(rand.NewPCG(1, 2))
	variant := func() JournalCheckpoint {
		c := heads[rng.IntN(len(heads))]
		switch rng.IntN(8) {
		case 0:
			c.MAC = strings.Repeat("0", 64) // 다른 분기
		case 1:
			c.Sequence += 50 // head 뒤
		case 2:
			c.JournalID = strings.Repeat("e", len(c.JournalID))
		case 3:
			c.Scope.RunRef = "other-run"
		case 4:
			c.Version = JournalVersion
		}
		return c
	}
	for round := range 200 {
		priors := make([]JournalCheckpoint, rng.IntN(12))
		for i := range priors {
			priors[i] = variant()
		}
		if len(priors) > 1 && rng.IntN(3) == 0 {
			priors = append(priors, priors[0]) // 같은 근거 두 번
		}
		for _, in := range inputs {
			assertInclusionsMatchExtension(t, in.name, in.input, priors, in.head)
		}
		_ = round
	}
	// 근거가 없으면 입력을 읽지 않는다(예전 봉인 확인도 저널을 읽지 않았다).
	if got, err := VerifyJournalV3Inclusions(t.Context(), iotestErrReader{}, journalTestKey, nil, head); err != nil || len(got) != 0 {
		t.Fatal("no priors read the journal", err)
	}
	// 대조할 수 있는 근거가 하나도 없으면(다른 저널·다른 회차) 저널을 읽지 않고 모두 포함 아님이다(단독 검증도 읽기 전에 거절).
	other := head
	other.JournalID = strings.Repeat("e", len(head.JournalID))
	scoped := head
	scoped.Scope.RunRef = "other-run"
	reads := &countingReader{}
	if got, err := VerifyJournalV3Inclusions(t.Context(), reads, journalTestKey, []JournalCheckpoint{other, scoped}, head); err != nil || len(got) != 2 || got[0] || got[1] || reads.calls != 0 {
		t.Fatal("ineligible priors read the journal", got, err, reads.calls)
	}
}

type iotestErrReader struct{}

// countingReader는 읽기 횟수만 센다(내용 없음).
type countingReader struct{ calls int }

func (r *countingReader) Read([]byte) (int, error) { r.calls++; return 0, io.EOF }

func (iotestErrReader) Read([]byte) (int, error) { return 0, errors.New("must not read") }

// 봉인 확인 시간 측정(2026-12-04): N=800 회차 크기의 Host 저널(사건 1800개, 행 평균 약 900바이트 — 12/4 마지막 체인
// Host 저널은 행 평균 885~908바이트)에서 근거 850개를 근거마다 따로 검증(예전)한 것과 한 번 훑기를 비교한다.
// go test -run '^$' -bench SealInclusions -benchtime 3x ./e2proxy
func BenchmarkSealInclusions(b *testing.B) {
	w := newJournalTestWriter()
	event := journalV3Event()
	j, err := newJournalWithHeader(w, journalTestKey, journalHeader{
		Version: JournalVersionV3, Scope: event.Scope, KeyRef: "fixture-key", CreatedAt: event.At,
	})
	if err != nil {
		b.Fatal(err)
	}
	const events, checks = 1800, 850
	heads := make([]JournalCheckpoint, 0, events)
	for i := 1; i <= events; i++ {
		e := event
		e.Index, e.Sequence = uint64(i), uint64(i)
		e.CallRef = "call-" + strings.Repeat("c", 80)
		e.CommandRef = "command-" + strings.Repeat("d", 80)
		if err := j.Record(context.Background(), e); err != nil {
			b.Fatal(err)
		}
		heads = append(heads, j.Checkpoint())
	}
	data, head := w.bytes(), j.Checkpoint()
	_ = j.Close()
	priors := make([]JournalCheckpoint, 0, checks)
	for i := range checks {
		priors = append(priors, heads[i*events/checks])
	}
	b.Logf("journal %d bytes, %d lines, %d checks", len(data), events+1, len(priors))
	b.Run("separate", func(b *testing.B) {
		for range b.N {
			for _, prior := range priors {
				if _, err := VerifyJournalV3Extension(context.Background(), bytes.NewReader(data), journalTestKey, prior, head); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("single_pass", func(b *testing.B) {
		for range b.N {
			got, err := VerifyJournalV3Inclusions(context.Background(), bytes.NewReader(data), journalTestKey, priors, head)
			if err != nil || len(got) != checks {
				b.Fatal(err)
			}
		}
	})
}
