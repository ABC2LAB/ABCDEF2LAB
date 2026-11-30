package llmrec

import (
	"log"
	"sync"
)

// recordBudget은 회차(task)별로 llm_records 본문 칸에 쓴 바이트를 센다. 한 프로세스의 Recorder(프로필마다 하나)가 같은
// 회차를 나눠 쓰므로 프로세스 전체에서 하나다. 처음 보는 회차는 DB에 이미 쓴 양에서 시작한다(준비·실행·후보 검증이 다른
// 프로세스여도 회차 총량을 넘지 않게).
type recordBudget struct {
	mu    sync.Mutex
	limit int64
	used  map[string]int64
}

var runRecordBudget = newRecordBudget(runRecordLimitBytes)

func newRecordBudget(limit int64) *recordBudget {
	return &recordBudget{limit: limit, used: map[string]int64{}}
}

// reserve는 n바이트를 쓸 수 있으면 잡고 true다. 표지·사유 코드도 이걸로 잡는다(상한 밖에서 따로 세는 몫이 없다).
// 이미 쓴 양을 읽지 못하면 오류다(상한을 지킬 수 없으니 호출자는 아무 글도 쓰지 않는다). 다음 호출이 다시 읽는다.
func (b *recordBudget) reserve(task string, n int64, load func() (int64, error)) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	used, ok := b.used[task]
	if !ok {
		stored, err := load()
		if err != nil {
			log.Print("[llmrec] 회차 기록량을 읽지 못해 이번 호출 글 칸을 남기지 않음")
			return false, err
		}
		used = stored
		b.used[task] = used
	}
	if used+n > b.limit {
		return false, nil
	}
	b.used[task] = used + n
	return true, nil
}

// release는 저장하지 못한 몫을 되돌린다.
func (b *recordBudget) release(task string, n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if used, ok := b.used[task]; ok {
		b.used[task] = max(used-n, 0)
	}
}
