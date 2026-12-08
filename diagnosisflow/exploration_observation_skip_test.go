package diagnosisflow

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"
)

// 결정안 docs/exploration-observation-failure-decision.md §5의 시험이다(합성 입력). 관찰 하나의 실패는 그 관찰만 실패한다.

// eventKinds는 공개 스냅숏에 남은 사건을 종류별로 센다.
func eventKinds(t *testing.T, c *Controller) map[string]int {
	t.Helper()
	s, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, e := range s.Events {
		out[e.Kind]++
	}
	return out
}

// 시험 1: 관찰 시각이 읽는 때보다 뒤여도 건너뛰지 않고 싣는다. 관찰 시각(at)은 경계가 찍은 값 그대로이고, 처음 본 때
// (first_at)에만 읽은 시각을 쓴다. 같은 순번을 다시 읽어도 충돌이 아니다(digest가 원래 시각으로 같다). 2026-12-07 VAmPI
// 회차는 1.035초 미래인 관찰 하나로 탐색이 실패했다.
func TestObservedTimeAheadIsLoadedWithOriginalTime(t *testing.T) {
	for name, ahead := range map[string]time.Duration{"1.035s": 1035 * time.Millisecond, "10m": 10 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			c, store, r, b := explorationFixture(t, Manual)
			row := observationFor(b, 1, "/read/api")
			row.At = time.Now().UTC().Add(ahead)
			r.rows[1] = row
			r.rows[2] = observationFor(b, 2, "/read/next")
			if n, err := c.ReportObserved(t.Context(), b, 1); err != nil || n != 1 {
				t.Fatal("미래 시각 관찰을 싣지 않음", n, err)
			}
			facts := c.DiscoveryInventory()
			if len(facts) != 1 || !facts[0].At.Equal(row.At) {
				t.Fatal("관찰 시각이 경계가 찍은 값이 아님", facts)
			}
			if !facts[0].FirstAt.Before(row.At) || facts[0].FirstAt.Before(row.At.Add(-ahead-time.Minute)) {
				t.Fatal("처음 본 때가 읽은 시각이 아님", facts[0].FirstAt, row.At)
			}
			if saved := store.records["prep-owned"].DiscoveryInventory; len(saved) != 1 || !saved[0].At.Equal(row.At) || !saved[0].FirstAt.Equal(facts[0].FirstAt) {
				t.Fatal("저장된 발견의 시각이 다름", saved)
			}
			if n, err := c.ReportObserved(t.Context(), b, 1); err != nil || n != 0 {
				t.Fatal("같은 순번 다시 읽기가 충돌", n, err)
			}
			if n, err := c.ReportObserved(t.Context(), b, 2); err != nil || n != 1 {
				t.Fatal("미래 시각 관찰 뒤 순번을 싣지 못함", n, err)
			}
			s, _ := c.Snapshot()
			if s.Stage != "crawling" || s.Counts.ExplorationRequests != 2 || s.Counts.InvalidPaths != 0 {
				t.Fatal("탐색 세션이 이어지지 않거나 수가 다름", s.Stage, s.Counts)
			}
			if kinds := eventKinds(t, c); kinds[EventExplorationObservedTimeAhead] != 1 || kinds["exploration_observed"] != 1 {
				t.Fatal("시계 어긋남 기록 수", kinds)
			}
			if e := discoveredEndpoint(t, c, "GET", "/read/api"); e == nil || e.DiscoveryConfidence != "observed" || !e.Visited {
				t.Fatal("미래 시각 관찰이 끝점으로 실리지 않음", e)
			}
		})
	}
}

// 시험 1(합침): 이미 있던 발견에 미래 시각 관찰이 합쳐지면 처음 본 때는 앞선 값 그대로다.
func TestObservedTimeAheadKeepsEarlierFirstAt(t *testing.T) {
	c, _, r, b := explorationFixture(t, Manual)
	first := observationFor(b, 1, "/read/api")
	first.At = time.Now().UTC().Add(-time.Minute)
	later := observationFor(b, 2, "/read/api")
	later.At = time.Now().UTC().Add(10 * time.Minute)
	r.rows[1], r.rows[2] = first, later
	for seq := uint64(1); seq <= 2; seq++ {
		if _, err := c.ReportObserved(t.Context(), b, seq); err != nil {
			t.Fatal(seq, err)
		}
	}
	facts := c.DiscoveryInventory()
	if len(facts) != 1 || !facts[0].FirstAt.Equal(first.At) || !facts[0].At.Equal(later.At) || facts[0].FirstSeq != 1 || facts[0].Seq != 2 || facts[0].ObservationCount != 2 {
		t.Fatal("합친 발견의 처음 본 때·관찰 시각", facts)
	}
}

// 시험 2: 관찰 시각이 읽는 때와 같거나 앞이면 지금과 같다(시각 그대로, 시계 어긋남 기록 없음). 읽은 때를 정해 주려고
// 싣기 함수를 직접 부른다.
func TestObservedTimeNotAheadIsUnchanged(t *testing.T) {
	for name, behind := range map[string]time.Duration{"same": 0, "past": 5 * time.Second} {
		t.Run(name, func(t *testing.T) {
			c, _, _, b := explorationFixture(t, Manual)
			row := observationFor(b, 1, "/read/api")
			c.mu.Lock()
			n, err := c.recordObservedLocked(t.Context(), b, 1, observationRead{o: row, readAt: row.At.Add(behind)})
			c.mu.Unlock()
			if err != nil || n != 1 {
				t.Fatal(n, err)
			}
			facts := c.DiscoveryInventory()
			if len(facts) != 1 || !facts[0].At.Equal(row.At) || !facts[0].FirstAt.Equal(row.At) {
				t.Fatal("시각이 바뀜", facts)
			}
			if kinds := eventKinds(t, c); kinds[EventExplorationObservedTimeAhead] != 0 || kinds["exploration_observed"] != 1 {
				t.Fatal("어긋나지 않은 관찰에 시계 어긋남 기록", kinds)
			}
		})
	}
}

// 미래 시각 판정에는 여유가 없다(결정안 §3-1): 관찰 시각이 읽은 때보다 조금이라도 뒤면 처음 본 때에 읽은 시각을 쓰고 시계
// 어긋남 기록을 남긴다. 읽은 때를 정해 주려고 싣기 함수를 직접 부른다.
func TestObservedTimeAheadHasNoTolerance(t *testing.T) {
	for name, ahead := range map[string]time.Duration{"1ns": time.Nanosecond, "300ms": 300 * time.Millisecond, "1s": time.Second} {
		t.Run(name, func(t *testing.T) {
			c, _, _, b := explorationFixture(t, Manual)
			row := observationFor(b, 1, "/read/api")
			readAt := row.At.Add(-ahead)
			c.mu.Lock()
			n, err := c.recordObservedLocked(t.Context(), b, 1, observationRead{o: row, readAt: readAt})
			c.mu.Unlock()
			if err != nil || n != 1 {
				t.Fatal(n, err)
			}
			facts := c.DiscoveryInventory()
			if len(facts) != 1 || !facts[0].At.Equal(row.At) || !facts[0].FirstAt.Equal(readAt) {
				t.Fatal("관찰 시각·처음 본 때", facts, readAt)
			}
			if kinds := eventKinds(t, c); kinds[EventExplorationObservedTimeAhead] != 1 || kinds["exploration_observed"] != 0 {
				t.Fatal("시계 어긋남 기록", kinds)
			}
		})
	}
}

// 시험 3·4: 관찰 하나의 모양 오류는 그 관찰만 건너뛴다. 발견 목록에 올리지 않고, 순번을 전진시켜 다시 읽어도 두 번 세지 않고,
// 다음 순번의 정상 관찰은 실린다. 전달되지 않은 행만 탐색 요청 수에 더하지 않는다.
func TestObservedShapeErrorSkipsOnlyThatObservation(t *testing.T) {
	const shape, missing, denied = EventExplorationObservedSkippedShapeInvalid, EventExplorationObservedSkippedTimeMissing, EventExplorationObservedSkippedNotForwarded
	for name, tc := range map[string]struct {
		change func(*ExplorationObservation)
		kind   string
		// method·status는 흐름 기록에 남는 값이다(형식에 안 맞는 값은 남기지 않는다).
		method string
		status int
	}{
		"missing time":      {func(o *ExplorationObservation) { o.At = time.Time{} }, missing, "GET", 200},
		"not forwarded":     {func(o *ExplorationObservation) { o.Forwarded = false }, denied, "GET", 200},
		"bad source":        {func(o *ExplorationObservation) { o.Source = "model" }, shape, "GET", 200},
		"bad kind":          {func(o *ExplorationObservation) { o.Kind = "other" }, shape, "GET", 200},
		"raw websocket":     {func(o *ExplorationObservation) { o.Transport = "raw_frames" }, shape, "GET", 200},
		"unknown method":    {func(o *ExplorationObservation) { o.Method = "UNKNOWN" }, shape, "", 200},
		"method notation":   {func(o *ExplorationObservation) { o.Method = "get" }, shape, "", 200},
		"long method":       {func(o *ExplorationObservation) { o.Method = strings.Repeat("G", 40) }, shape, "", 200},
		"status no reply":   {func(o *ExplorationObservation) { o.ResponseReceived = false }, shape, "GET", 200},
		"status out of set": {func(o *ExplorationObservation) { o.Status = 999 }, shape, "GET", 0},
		"query key value":   {func(o *ExplorationObservation) { o.QueryKeys = []string{"q=secret"} }, shape, "GET", 200},
		"body key value":    {func(o *ExplorationObservation) { o.BodyKeys = []string{"q=secret"} }, shape, "GET", 200},
		"header value":      {func(o *ExplorationObservation) { o.ContentType = "application/json; token=secret" }, shape, "GET", 200},
		// 모양 오류이면서 흐름 표기로 담지 못하는 경로(범위 안): 모양 오류 사유로 건너뛰고 형식 밖 경로로는 세지 않는다.
		"unrepresentable": {func(o *ExplorationObservation) { o.Source, o.Path = "model", "/read/api/*" }, shape, "GET", 200},
		// 전달되지 않은 행은 보낸 요청이 아니라서 범위 밖 경로·승인 안 된 메서드여도 건너뛴다.
		"not forwarded outside": {func(o *ExplorationObservation) { o.Forwarded, o.Path, o.Method = false, "/other", "DELETE" }, denied, "DELETE", 200},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, r, b := explorationFixture(t, Manual)
			o := observationFor(b, 1, "/read/api")
			tc.change(&o)
			r.rows[1] = o
			r.rows[2] = observationFor(b, 2, "/read/next")
			for range 2 {
				if n, err := c.ReportObserved(t.Context(), b, 1); err != nil || n != 0 {
					t.Fatal("모양 오류 관찰이 세션을 실패시키거나 실림", n, err)
				}
			}
			if n, err := c.ReportObserved(t.Context(), b, 2); err != nil || n != 1 {
				t.Fatal("건너뛴 뒤 다음 순번을 싣지 못함", n, err)
			}
			s, _ := c.Snapshot()
			want := uint64(2)
			if tc.kind == denied {
				want = 1
			}
			if s.Stage != "crawling" || s.Counts.ExplorationRequests != want || s.Counts.InvalidPaths != 0 {
				t.Fatal("건너뛴 관찰을 잘못 셈", s.Stage, s.Counts)
			}
			skipped := 0
			for _, e := range s.Events {
				if strings.HasPrefix(e.Kind, EventExplorationObservedSkipped) {
					skipped++
					if e.Kind != tc.kind || e.Path != "" || e.Method != tc.method || e.Status != tc.status {
						t.Fatal("건너뛴 기록의 종류·칸", e)
					}
				}
			}
			if skipped != 1 {
				t.Fatal("건너뛴 기록 수", skipped)
			}
			facts := c.DiscoveryInventory()
			if len(facts) != 1 || facts[0].Path != "/read/next" {
				t.Fatal("건너뛴 관찰이 발견 목록에 있음", facts)
			}
			if discoveredEndpoint(t, c, "GET", "/read/api") != nil {
				t.Fatal("건너뛴 관찰이 끝점으로 실림")
			}
		})
	}
}

// 시험 5: 읽은 답 자체를 믿을 수 없거나 경계·흐름 기록을 믿을 수 없는 경우는 지금처럼 오류다(부른 쪽이 세션을 닫는다).
// 흐름에는 아무것도 남기지 않는다.
func TestObservedUntrustedReadStillFails(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*ExplorationObservation)
		want   error
	}{
		"binding": {func(o *ExplorationObservation) { o.Binding.SessionRef = "session-other" }, ErrExplorationObservation},
		"seq":     {func(o *ExplorationObservation) { o.Seq = 9 }, ErrExplorationObservation},
		// 결속이 다르면 다른 칸의 모양이 틀렸어도 건너뛰지 않는다.
		"binding with shape error": {func(o *ExplorationObservation) { o.Binding.RunRef, o.Source = "run-other", "model" }, ErrExplorationObservation},
		"seq not forwarded":        {func(o *ExplorationObservation) { o.Seq, o.Forwarded = 9, false }, ErrExplorationObservation},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, r, b := explorationFixture(t, Manual)
			o := observationFor(b, 1, "/read/api")
			tc.change(&o)
			r.rows[1] = o
			if _, err := c.ReportObserved(t.Context(), b, 1); !errors.Is(err, tc.want) {
				t.Fatal("믿을 수 없는 답을 받아들임", err)
			}
			s, _ := c.Snapshot()
			if kinds := eventKinds(t, c); s.Counts.ExplorationRequests != 0 || len(c.DiscoveryInventory()) != 0 || kinds[EventExplorationObservedSkippedShapeInvalid]+kinds[EventExplorationObservedSkippedNotForwarded] != 0 {
				t.Fatal("믿을 수 없는 답을 흐름에 남김", s.Counts, kinds)
			}
		})
	}
	t.Run("read failure", func(t *testing.T) {
		c, _, _, b := explorationFixture(t, Manual)
		if _, err := c.ReportObserved(t.Context(), b, 1); !errors.Is(err, ErrUnavailable) {
			t.Fatal("경계 읽기 실패", err)
		}
		if _, err := c.ReportObserved(t.Context(), b, 0); !errors.Is(err, ErrExplorationObservation) {
			t.Fatal("순번 0", err)
		}
	})
	t.Run("sequence goes back", func(t *testing.T) {
		c, _, r, b := explorationFixture(t, Manual)
		// 건너뛴 순번도 흐름 순번을 전진시키므로, 그 앞 순번은 순번이 뒤로 간 것이다.
		skipped := observationFor(b, 2, "/read/api")
		skipped.Source = "model"
		r.rows[1], r.rows[2] = observationFor(b, 1, "/read/first"), skipped
		if n, err := c.ReportObserved(t.Context(), b, 2); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if _, err := c.ReportObserved(t.Context(), b, 1); !errors.Is(err, ErrConflict) {
			t.Fatal("순번이 뒤로 갔는데 받아들임", err)
		}
		// 건너뛴 순번의 내용이 바뀌어 다시 오면 순번 충돌이다.
		skipped.Kind = "other"
		r.rows[2] = skipped
		if _, err := c.ReportObserved(t.Context(), b, 2); !errors.Is(err, ErrConflict) {
			t.Fatal("건너뛴 순번의 다른 내용을 받아들임", err)
		}
	})
}

// 시험 8: 범위 밖 관찰은 지금처럼 관찰 오류다(결정안 §4, 이동찬 결정 2026-12-08). 전달된 관찰이 승인 메서드·흐름 범위 밖이면
// 경계와 흐름의 판정이 어긋난 것이라, 다른 칸의 모양이 틀렸어도 건너뛰지 않는다. 발견 목록에 실리지 않고 건너뛴 기록도 없다.
func TestObservedOutOfScopeStillFailsEvenWithShapeError(t *testing.T) {
	for name, change := range map[string]func(*ExplorationObservation){
		"method":                 func(o *ExplorationObservation) { o.Method = "DELETE" },
		"outside":                func(o *ExplorationObservation) { o.Path = "/other" },
		"excluded":               func(o *ExplorationObservation) { o.Path = "/read/excluded/item" },
		"unrepresentable out":    func(o *ExplorationObservation) { o.Path = "/other/*" },
		"method, bad source":     func(o *ExplorationObservation) { o.Method, o.Source = "DELETE", "model" },
		"outside, bad header":    func(o *ExplorationObservation) { o.Path, o.ContentType = "/other", "application/json; token=secret" },
		"outside, missing time":  func(o *ExplorationObservation) { o.Path, o.At = "/other", time.Time{} },
		"excluded, bad kind":     func(o *ExplorationObservation) { o.Path, o.Kind = "/read/excluded/item", "other" },
		"glob out, bad status":   func(o *ExplorationObservation) { o.Path, o.Status = "/other/*", 999 },
		"query path, bad source": func(o *ExplorationObservation) { o.Path, o.Source = "/read?q=secret", "model" },
	} {
		t.Run(name, func(t *testing.T) {
			c, _, r, b := explorationFixture(t, Manual)
			o := observationFor(b, 1, "/read/api")
			change(&o)
			r.rows[1] = o
			if _, err := c.ReportObserved(t.Context(), b, 1); !errors.Is(err, ErrExplorationObservation) {
				t.Fatal("범위 밖 관찰을 건너뛰거나 실음", err)
			}
			s, _ := c.Snapshot()
			if s.Counts.ExplorationRequests != 0 || s.Counts.InvalidPaths != 0 || len(c.DiscoveryInventory()) != 0 {
				t.Fatal("범위 밖 관찰을 셈", s.Counts)
			}
			for kind := range eventKinds(t, c) {
				if strings.HasPrefix(kind, EventExplorationObservedSkipped) || kind == "exploration_observed" || kind == EventExplorationObservedTimeAhead {
					t.Fatal("범위 밖 관찰을 흐름에 남김", kind)
				}
			}
		})
	}
}

// 상한 마감 뒤 싣기(ReportCapCloseObserved)는 지금 동작 그대로다(결정안 §3-4): 모양 오류인 관찰은 흐름에 남기지 않고 관찰
// 오류로 돌려 부른 쪽이 그것만 뺀다. 미래 시각 관찰만 평소처럼 싣는다.
func TestCapCloseObservedKeepsShapeErrorAndLoadsTimeAhead(t *testing.T) {
	c, _, r, b := explorationFixture(t, Manual)
	bad := observationFor(b, 1, "/read/bad")
	bad.Source = "model"
	ahead := observationFor(b, 2, "/read/ahead")
	ahead.At = time.Now().UTC().Add(10 * time.Minute)
	r.rows[1], r.rows[2] = bad, ahead
	r.closed = true
	if _, err := c.ReportCapCloseObserved(t.Context(), b, 1); !errors.Is(err, ErrExplorationObservation) {
		t.Fatal("마감 뒤 모양 오류 관찰", err)
	}
	if s, _ := c.Snapshot(); s.Counts.ExplorationRequests != 0 || len(s.Events) == 0 || eventKinds(t, c)[EventExplorationObservedSkippedShapeInvalid] != 0 {
		t.Fatal("마감 뒤 모양 오류 관찰을 흐름에 남김", s.Counts)
	}
	if n, err := c.ReportCapCloseObserved(t.Context(), b, 2); err != nil || n != 1 {
		t.Fatal("마감 뒤 미래 시각 관찰을 싣지 않음", n, err)
	}
	facts := c.DiscoveryInventory()
	if len(facts) != 1 || !facts[0].At.Equal(ahead.At) || !facts[0].FirstAt.Before(ahead.At) || eventKinds(t, c)[EventExplorationObservedTimeAhead] != 1 {
		t.Fatal("마감 뒤 미래 시각 관찰의 시각·기록", facts)
	}
}

// 서버가 가져온 요청(크롤)의 관찰도 같다. 미래 시각이면 싣고 본문을 읽고, 모양 오류면 그 관찰만 건너뛰고 받은 본문은 쓰지
// 않은 채 다음 경로로 간다. 건너뛴 끝점은 방문하지 못한 채로 남아 탐색이 부분으로 끝난다.
func TestCrawlExplorationSkipsShapeErrorAndLoadsTimeAhead(t *testing.T) {
	c, _, reader, b := explorationFixture(t, Manual)
	calls := 0
	handled, err := c.CrawlExploration(t.Context(), b, func(_ context.Context, target string) (ExplorationFetchResult, error) {
		calls++
		path := strings.TrimPrefix(target, c.origin)
		body := []byte(`<a href="/read/second">next</a>`)
		o := observationFor(b, uint64(calls), path)
		o.Kind, o.Source, o.ResponseContentType, o.ResponseSHA256 = "page", SourceBrowserNavigation, "text/html", sha256.Sum256(body)
		if calls == 1 {
			o.At = time.Now().UTC().Add(10 * time.Minute)
		} else {
			body = []byte(`<a href="/read/from-skipped">must not be read</a>`)
			o.ResponseSHA256 = sha256.Sum256(body)
			o.Transport = "raw_frames"
		}
		reader.rows[o.Seq] = o
		return ExplorationFetchResult{Seq: o.Seq, Body: body, Complete: true}, nil
	})
	if !handled || err != nil || calls != 2 {
		t.Fatal("모양 오류 관찰 하나로 크롤이 실패", calls, err)
	}
	s, _ := c.Snapshot()
	kinds := eventKinds(t, c)
	if s.Stage != "crawling" || !s.ExplorationPartial || s.Counts.ExplorationRequests != 2 || kinds[EventExplorationObservedTimeAhead] != 1 || kinds[EventExplorationObservedSkippedShapeInvalid] != 1 {
		t.Fatal("크롤 관찰 기록", s.Stage, s.ExplorationPartial, s.Counts, kinds)
	}
	if e := discoveredEndpoint(t, c, "GET", "/read"); e == nil || !e.Visited {
		t.Fatal("미래 시각 크롤 관찰이 방문으로 실리지 않음", e)
	}
	if e := discoveredEndpoint(t, c, "GET", "/read/second"); e == nil || e.Visited {
		t.Fatal("건너뛴 끝점이 방문으로 남음", e)
	}
	if discoveredEndpoint(t, c, "GET", "/read/from-skipped") != nil {
		t.Fatal("건너뛴 관찰의 본문을 읽음")
	}
}
