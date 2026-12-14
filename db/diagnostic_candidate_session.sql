-- 범용 재현 검증 세션(llm/v2) 저장. 계약: docs/contracts/selected-candidate-generic-verification.md §11.
-- 이 표들도 실행 권한이나 대상 HTTP 송신 권한을 주지 않는다. 대상 송신은 라운드 계획의 정확한 digest에 대한 운영자 결정과
-- 보호 실행기의 E② 발급으로만 일어난다. 모든 행은 추가만 되고, 결속 트리거가 세션의 최신 사건과 이어진 행만 받는다.
-- 모델 출력·가설·전이는 구조 근거와 모델 문장만 담는다(대상 응답 본문·자격·쿠키·원문 URL 없음).

-- 세션의 모델 호출 수 = 모델 호출 중 상태(처음 저장 근거 검토·재검토) 사건 수. 검토 행 번호가 이 값과 같아야 하므로 호출 하나에 검토 하나다.
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_model_calls(p_request bigint) RETURNS integer
LANGUAGE sql STABLE AS $$
    SELECT count(*)::integer FROM diagnostic_candidate_verification_events
    WHERE request_id=p_request AND process_state IN ('checking_stored_evidence','assessing')
$$;

-- 같은 요청의 사건과 결속 행은 하나의 순서로 검사한다. 서로 다른 표의 INSERT가
-- READ COMMITTED에서 상대의 미커밋 행을 못 보고 둘 다 통과하는 일을 막는다.
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_lock(p_request bigint) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM id FROM diagnostic_candidate_verification_requests WHERE id=p_request FOR UPDATE;
END;
$$;

-- 가설 판본은 프로그램이 판본 규칙(claimverify.CommitRevision)을 통과시킨 것만 남는다. 판본은 1부터 하나씩 늘고 모델 호출 하나에 하나까지다.
CREATE TABLE IF NOT EXISTS diagnostic_candidate_verification_hypotheses (
    request_id bigint NOT NULL REFERENCES diagnostic_candidate_verification_requests(id) ON DELETE CASCADE,
    revision integer NOT NULL CHECK (revision BETWEEN 1 AND 16),
    review_seq integer NOT NULL CHECK (review_seq BETWEEN 1 AND 16),
    hypothesis jsonb NOT NULL CHECK (jsonb_typeof(hypothesis)='object' AND octet_length(hypothesis::text) <= 16384),
    hypothesis_digest text NOT NULL CHECK (hypothesis_digest ~ '^[0-9a-f]{64}$'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (request_id, revision),
    UNIQUE (request_id, review_seq)
);
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_hypothesis_bind() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM diagnostic_candidate_session_lock(NEW.request_id);
    IF NOT EXISTS (
        SELECT 1 FROM diagnostic_candidate_verification_requests q
        JOIN LATERAL (SELECT process_state FROM diagnostic_candidate_verification_events
            WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
        WHERE q.id=NEW.request_id AND q.method='llm/v2'
          AND e.process_state IN ('checking_stored_evidence','assessing')
          AND NEW.review_seq=diagnostic_candidate_session_model_calls(q.id)
          AND NEW.revision=1+COALESCE((SELECT max(h.revision) FROM diagnostic_candidate_verification_hypotheses h WHERE h.request_id=q.id),0)
          AND NEW.hypothesis->>'version'='claimverify/hypothesis-v1'
          AND NEW.hypothesis->>'revision'=NEW.revision::text
    ) THEN
        RAISE EXCEPTION 'selected session hypothesis binding invalid' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS diagnostic_candidate_session_hypothesis_bind_insert ON diagnostic_candidate_verification_hypotheses;
CREATE TRIGGER diagnostic_candidate_session_hypothesis_bind_insert
BEFORE INSERT ON diagnostic_candidate_verification_hypotheses
FOR EACH ROW EXECUTE FUNCTION diagnostic_candidate_session_hypothesis_bind();

-- 모델 검토 하나 = 모델 단계 하나. 단계 하나는 제공자 요청 하나이고, 요청 한도(429) 뒤에만 한 번 다시 보내 둘이 된다
-- (model_requests 1~2, server.CandidateSessionStepModelRequests). 모델 출력(proposal)과 프로그램이 정한 전이(transition: 다음
-- 단계·사실 검토·뺀 행동·결론)를 함께 남긴다. 사용량은 여기에만 있다(llm/v2 판정 행은 0). 한 세션은 한 모델 설정으로만 돈다.
CREATE TABLE IF NOT EXISTS diagnostic_candidate_verification_reviews (
    request_id bigint NOT NULL REFERENCES diagnostic_candidate_verification_requests(id) ON DELETE CASCADE,
    seq integer NOT NULL CHECK (seq BETWEEN 1 AND 16),
    round integer NOT NULL CHECK (round BETWEEN 0 AND 8),
    hypothesis_revision integer NOT NULL,
    proposal jsonb NOT NULL CHECK (jsonb_typeof(proposal)='object' AND octet_length(proposal::text) <= 32768),
    proposal_digest text NOT NULL CHECK (proposal_digest ~ '^[0-9a-f]{64}$'),
    transition jsonb NOT NULL CHECK (jsonb_typeof(transition)='object' AND octet_length(transition::text) <= 32768),
    transition_digest text NOT NULL CHECK (transition_digest ~ '^[0-9a-f]{64}$'),
    next text NOT NULL CHECK (next IN ('plan_round','await_operator','conclude')),
    profile_id bigint NOT NULL CHECK (profile_id > 0),
    model_requests integer NOT NULL CONSTRAINT candidate_review_model_requests_check CHECK (model_requests IN (1,2)),
    input_tokens bigint NOT NULL CHECK (input_tokens >= 0),
    output_tokens bigint NOT NULL CHECK (output_tokens >= 0),
    cost_usd_micros bigint NOT NULL CHECK (cost_usd_micros >= 0),
    reviewed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (request_id, seq),
    FOREIGN KEY (request_id, hypothesis_revision)
        REFERENCES diagnostic_candidate_verification_hypotheses(request_id, revision) ON DELETE CASCADE
);
-- 이미 있는 표의 옛 열 CHECK(model_requests = 1)를 1~2로 바꾼다(D-57 (가), 2026-12-15). 옛 자동 이름은 63자 상한에서 잘려
-- 이름으로 찾지 않고 정의로 찾는다(판정 표 model_requests 변경과 같은 방식). 두 번 돌려도 같은 결과다.
DO $reviewrequests$
DECLARE
    c record;
BEGIN
    FOR c IN SELECT conname FROM pg_constraint WHERE conrelid='diagnostic_candidate_verification_reviews'::regclass
        AND contype='c' AND pg_get_constraintdef(oid) LIKE '%model_requests = 1)%' LOOP
        EXECUTE format('ALTER TABLE diagnostic_candidate_verification_reviews DROP CONSTRAINT %I', c.conname);
    END LOOP;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='diagnostic_candidate_verification_reviews'::regclass
        AND contype='c' AND conname='candidate_review_model_requests_check') THEN
        ALTER TABLE diagnostic_candidate_verification_reviews ADD CONSTRAINT candidate_review_model_requests_check CHECK (model_requests IN (1,2));
    END IF;
END
$reviewrequests$;
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_review_bind() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM diagnostic_candidate_session_lock(NEW.request_id);
    IF NOT EXISTS (
        SELECT 1 FROM diagnostic_candidate_verification_requests q
        JOIN LATERAL (SELECT process_state,round FROM diagnostic_candidate_verification_events
            WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
        WHERE q.id=NEW.request_id AND q.method='llm/v2'
          AND e.process_state IN ('checking_stored_evidence','assessing') AND e.round=NEW.round
          AND NEW.seq=diagnostic_candidate_session_model_calls(q.id)
          AND NEW.hypothesis_revision=(SELECT max(h.revision) FROM diagnostic_candidate_verification_hypotheses h WHERE h.request_id=q.id)
          AND NEW.next=NEW.transition->>'next'
          AND NEW.proposal->>'version'='claimverify/round-v1'
          AND NEW.proposal->>'candidate_id'=q.candidate_id::text
          -- 마지막 라운드에서는 다음 라운드를 계획할 수 없다(사건 라운드 상한 8).
          AND (NEW.next<>'plan_round' OR NEW.round<8)
          AND NOT EXISTS (SELECT 1 FROM diagnostic_candidate_verification_reviews r
              WHERE r.request_id=q.id AND r.profile_id<>NEW.profile_id)
    ) THEN
        RAISE EXCEPTION 'selected session review binding invalid' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS diagnostic_candidate_session_review_bind_insert ON diagnostic_candidate_verification_reviews;
CREATE TRIGGER diagnostic_candidate_session_review_bind_insert
BEFORE INSERT ON diagnostic_candidate_verification_reviews
FOR EACH ROW EXECUTE FUNCTION diagnostic_candidate_session_review_bind();

-- 라운드 계획은 바로 앞 검토(다음 단계 plan_round)의 전이 digest에 묶인 불변 제안이다. 라운드마다 하나이고, 그 정확한 digest에 대한
-- 운영자 결정만 보호 실행기가 새 후속 task를 만들게 한다. 반복 편의를 위한 포괄 승인은 없다.
CREATE TABLE IF NOT EXISTS diagnostic_candidate_verification_round_plans (
    request_id bigint NOT NULL REFERENCES diagnostic_candidate_verification_requests(id) ON DELETE CASCADE,
    round integer NOT NULL CHECK (round BETWEEN 1 AND 8),
    review_seq integer NOT NULL,
    plan jsonb NOT NULL CHECK (jsonb_typeof(plan)='object' AND octet_length(plan::text) <= 8192),
    plan_digest text NOT NULL CHECK (plan_digest ~ '^[0-9a-f]{64}$'),
    target_id text NOT NULL CHECK (length(target_id) BETWEEN 1 AND 128),
    target_revision bigint NOT NULL CHECK (target_revision > 0),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (request_id, round),
    UNIQUE (request_id, review_seq),
    FOREIGN KEY (request_id, review_seq) REFERENCES diagnostic_candidate_verification_reviews(request_id, seq) ON DELETE CASCADE,
    CHECK (expires_at > created_at)
);
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_plan_bind() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM diagnostic_candidate_session_lock(NEW.request_id);
    IF NOT EXISTS (
        SELECT 1 FROM diagnostic_candidate_verification_requests q
        JOIN LATERAL (SELECT process_state,round FROM diagnostic_candidate_verification_events
            WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
        JOIN LATERAL (SELECT seq,next,transition_digest FROM diagnostic_candidate_verification_reviews
            WHERE request_id=q.id ORDER BY seq DESC LIMIT 1) r ON true
        WHERE q.id=NEW.request_id AND q.method='llm/v2'
          AND e.process_state='analysis_ready' AND NEW.round=e.round+1
          AND r.seq=NEW.review_seq AND r.next='plan_round'
          AND NEW.plan->>'version'='candidate-round-plan/v1'
          AND NEW.plan->>'task_id'=q.task_id::text
          AND NEW.plan->>'candidate_id'=q.candidate_id::text
          AND NEW.plan->>'evidence_digest'=q.original_evidence_digest
          AND NEW.plan->>'original_run_ref'=q.original_run_ref
          AND NEW.plan->>'round'=NEW.round::text
          AND NEW.plan->>'review_digest'=r.transition_digest
          AND NEW.plan->>'target_id'=NEW.target_id
          AND NEW.plan->>'target_revision'=NEW.target_revision::text
          AND NEW.expires_at>clock_timestamp()
    ) THEN
        RAISE EXCEPTION 'selected session plan binding invalid' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS diagnostic_candidate_session_plan_bind_insert ON diagnostic_candidate_verification_round_plans;
CREATE TRIGGER diagnostic_candidate_session_plan_bind_insert
BEFORE INSERT ON diagnostic_candidate_verification_round_plans
FOR EACH ROW EXECUTE FUNCTION diagnostic_candidate_session_plan_bind();

CREATE TABLE IF NOT EXISTS diagnostic_candidate_verification_round_decisions (
    request_id bigint NOT NULL,
    round integer NOT NULL,
    plan_digest text NOT NULL CHECK (plan_digest ~ '^[0-9a-f]{64}$'),
    decision text NOT NULL CHECK (decision IN ('approved','rejected')),
    decided_by text NOT NULL CHECK (length(decided_by) BETWEEN 1 AND 128),
    decided_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (request_id, round),
    FOREIGN KEY (request_id, round) REFERENCES diagnostic_candidate_verification_round_plans(request_id, round) ON DELETE CASCADE
);
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_decision_bind() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM diagnostic_candidate_session_lock(NEW.request_id);
    IF NOT EXISTS (
        SELECT 1 FROM diagnostic_candidate_verification_round_plans p
        JOIN diagnostic_candidate_verification_requests q ON q.id=p.request_id
        JOIN LATERAL (SELECT process_state,round FROM diagnostic_candidate_verification_events
            WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
        WHERE p.request_id=NEW.request_id AND p.round=NEW.round AND p.plan_digest=NEW.plan_digest
          AND p.expires_at>clock_timestamp() AND q.method='llm/v2' AND q.requester=NEW.decided_by
          AND e.process_state='awaiting_approval' AND e.round=NEW.round
    ) THEN
        RAISE EXCEPTION 'selected session decision binding invalid' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS diagnostic_candidate_session_decision_bind_insert ON diagnostic_candidate_verification_round_decisions;
CREATE TRIGGER diagnostic_candidate_session_decision_bind_insert
BEFORE INSERT ON diagnostic_candidate_verification_round_decisions
FOR EACH ROW EXECUTE FUNCTION diagnostic_candidate_session_decision_bind();

-- 승인된 라운드 하나 = 새 후속 E② task 하나. 원본 task·다른 라운드·다른 방법의 후속 task를 다시 쓰지 않는다.
CREATE TABLE IF NOT EXISTS diagnostic_candidate_verification_round_executions (
    request_id bigint NOT NULL,
    round integer NOT NULL,
    followup_task_id bigint NOT NULL UNIQUE REFERENCES tasks(id) ON DELETE RESTRICT,
    approval_event_id bigint NOT NULL UNIQUE REFERENCES diagnostic_candidate_verification_events(id) ON DELETE RESTRICT,
    plan_digest text NOT NULL CHECK (plan_digest ~ '^[0-9a-f]{64}$'),
    run_ref text NOT NULL CHECK (length(run_ref) BETWEEN 1 AND 256),
    scope_digest text NOT NULL CHECK (scope_digest ~ '^[0-9a-f]{64}$'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (request_id, round),
    UNIQUE (request_id, run_ref),
    FOREIGN KEY (request_id, round) REFERENCES diagnostic_candidate_verification_round_decisions(request_id, round) ON DELETE CASCADE
);
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_execution_bind() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM diagnostic_candidate_session_lock(NEW.request_id);
    PERFORM id FROM tasks WHERE id=NEW.followup_task_id FOR UPDATE;
    IF NOT EXISTS (
        SELECT 1 FROM diagnostic_candidate_verification_requests q
        JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=q.id AND p.round=NEW.round
        JOIN diagnostic_candidate_verification_round_decisions d ON d.request_id=q.id AND d.round=NEW.round
        JOIN LATERAL (SELECT id,process_state,round,verdict FROM diagnostic_candidate_verification_events
            WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON e.id=NEW.approval_event_id
        JOIN tasks t ON t.id=NEW.followup_task_id AND t.deleted_at IS NULL
        WHERE q.id=NEW.request_id AND q.method='llm/v2' AND q.task_id<>NEW.followup_task_id
          AND p.plan_digest=NEW.plan_digest AND d.plan_digest=p.plan_digest AND d.decision='approved'
          AND e.process_state='approved' AND e.round=NEW.round AND e.verdict IS NULL
          AND t.paused AND NOT t.queued AND t.first_run_at IS NULL AND t.completed_at IS NULL
    ) OR EXISTS (SELECT 1 FROM diagnostic_candidate_verification_executions x WHERE x.followup_task_id=NEW.followup_task_id)
      OR EXISTS (SELECT 1 FROM diagnostic_candidate_access_review_executions x WHERE x.followup_task_id=NEW.followup_task_id) THEN
        RAISE EXCEPTION 'selected session execution binding invalid' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS diagnostic_candidate_session_execution_bind_insert ON diagnostic_candidate_verification_round_executions;
CREATE TRIGGER diagnostic_candidate_session_execution_bind_insert
BEFORE INSERT ON diagnostic_candidate_verification_round_executions
FOR EACH ROW EXECUTE FUNCTION diagnostic_candidate_session_execution_bind();

-- 운영자 업무 답변은 진술이지 송신 승인이 아니다. 질문은 판본을 거쳐도 번호·문구가 그대로라(판본 규칙) 번호 하나에 답 하나다.
-- 답은 그 질문을 묻고 운영자를 기다린 검토(await_operator)에 묶이고, 질문·답 digest는 저장 경계에서 다시 계산해 맞춘다.
CREATE TABLE IF NOT EXISTS diagnostic_candidate_verification_round_answers (
    request_id bigint NOT NULL REFERENCES diagnostic_candidate_verification_requests(id) ON DELETE RESTRICT,
    question_index integer NOT NULL CHECK (question_index BETWEEN 1 AND 4),
    review_seq integer NOT NULL,
    hypothesis_revision integer NOT NULL,
    question_digest text NOT NULL CHECK (question_digest ~ '^[0-9a-f]{64}$'),
    answer text NOT NULL CHECK (length(answer) BETWEEN 1 AND 4096),
    answer_digest text NOT NULL CHECK (answer_digest ~ '^[0-9a-f]{64}$'),
    answered_by text NOT NULL CHECK (length(answered_by) BETWEEN 1 AND 128),
    answered_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (request_id, question_index),
    FOREIGN KEY (request_id, review_seq) REFERENCES diagnostic_candidate_verification_reviews(request_id, seq) ON DELETE RESTRICT,
    FOREIGN KEY (request_id, hypothesis_revision)
        REFERENCES diagnostic_candidate_verification_hypotheses(request_id, revision) ON DELETE RESTRICT
);
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_answer_bind() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM diagnostic_candidate_session_lock(NEW.request_id);
    IF NOT EXISTS (
        SELECT 1 FROM diagnostic_candidate_verification_requests q
        JOIN LATERAL (SELECT process_state FROM diagnostic_candidate_verification_events
            WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
        JOIN LATERAL (SELECT seq,next,hypothesis_revision FROM diagnostic_candidate_verification_reviews
            WHERE request_id=q.id ORDER BY seq DESC LIMIT 1) r ON true
        JOIN diagnostic_candidate_verification_hypotheses h ON h.request_id=q.id AND h.revision=r.hypothesis_revision
        WHERE q.id=NEW.request_id AND q.method='llm/v2' AND q.requester=NEW.answered_by
          AND e.process_state='analysis_ready' AND r.seq=NEW.review_seq AND r.next='await_operator'
          AND h.revision=NEW.hypothesis_revision
          AND jsonb_typeof(h.hypothesis->'business_questions')='array'
          AND jsonb_array_length(h.hypothesis->'business_questions')>=NEW.question_index
          AND jsonb_typeof(h.hypothesis->'business_questions'->(NEW.question_index-1))='string'
          AND NEW.question_digest=encode(sha256(convert_to(h.hypothesis->'business_questions'->>(NEW.question_index-1),'UTF8')),'hex')
          AND NEW.answer_digest=encode(sha256(convert_to(NEW.answer,'UTF8')),'hex')
    ) THEN
        RAISE EXCEPTION 'selected session answer binding invalid' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS diagnostic_candidate_session_answer_bind_insert ON diagnostic_candidate_verification_round_answers;
CREATE TRIGGER diagnostic_candidate_session_answer_bind_insert
BEFORE INSERT ON diagnostic_candidate_verification_round_answers
FOR EACH ROW EXECUTE FUNCTION diagnostic_candidate_session_answer_bind();

-- llm/v2 판정 행(기존 판정 표)은 방금 끝난 모델 호출의 검토가 결론(conclude)일 때만, 그 검토 전이 digest에 묶여 들어간다.
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_verdict_valid(v diagnostic_candidate_verification_verdicts) RETURNS boolean
LANGUAGE plpgsql AS $$
DECLARE
    ok boolean;
BEGIN
    PERFORM diagnostic_candidate_session_lock(v.request_id);
    SELECT true INTO ok FROM diagnostic_candidate_verification_requests q
    JOIN LATERAL (SELECT process_state,round FROM diagnostic_candidate_verification_events
        WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
    JOIN LATERAL (SELECT seq,round,next,profile_id,transition_digest FROM diagnostic_candidate_verification_reviews
        WHERE request_id=q.id ORDER BY seq DESC LIMIT 1) r ON true
    WHERE q.id=v.request_id AND q.method='llm/v2'
      AND e.process_state IN ('checking_stored_evidence','assessing')
      AND r.seq=diagnostic_candidate_session_model_calls(q.id) AND r.round=e.round AND r.next='conclude'
      AND r.profile_id=v.profile_id AND v.result->>'review_digest'=r.transition_digest
      AND v.result->>'verdict' IN ('confirmed','negative','insufficient')
      AND v.model_requests=0 AND v.input_tokens=0 AND v.output_tokens=0 AND v.cost_usd_micros=0;
    RETURN COALESCE(ok, false);
END;
$$;

-- llm/v2 사건 전이. 단계는 앞 사건 바로 다음이고 끝난 세션(완료·실패·취소·만료·거절) 뒤에는 사건이 없다.
--   requested(0) → checking_stored_evidence(0, 모델 호출) → analysis_ready | completed
--   analysis_ready(r) → awaiting_approval(r+1, 계획) → approved | rejected | expired
--   approved(r) → running(r, 실행 결속) → evidence_ready(r) → assessing(r, 모델 호출) → analysis_ready | completed
--   analysis_ready(r) → assessing(r, 운영자 답 뒤 재검토, 대상 요청 없음)
-- 쓰기 역할: 관리 API는 요청·계획 대기·결정·계획 만료와 실행 전 취소만, 실행 역할은 모델 호출·실행·판정·실패·세션 만료와 실행 중 취소만 쓴다.
-- 모델 호출 중·송신 중 상태는 재시작 때 다시 보내지 않고 실패로 끝낸다(복구는 실행 역할의 실패 사건으로만).
CREATE OR REPLACE FUNCTION diagnostic_candidate_session_event_valid(e diagnostic_candidate_verification_events) RETURNS boolean
LANGUAGE plpgsql AS $$
DECLARE
    prev diagnostic_candidate_verification_events;
    r diagnostic_candidate_verification_reviews;
    api boolean := current_user='product_api';
    runtime boolean := current_user='product_runtime';
    calls integer;
    ok boolean;
BEGIN
    PERFORM diagnostic_candidate_session_lock(e.request_id);
    IF e.rule_version<>'selected/llm-v2' OR e.round IS NULL OR e.verdict IS NOT DISTINCT FROM 'unsupported' OR
       (e.process_state='completed') <> (e.verdict IS NOT NULL) OR
       (e.process_state='approved') <> (e.approval_ref<>'') THEN
        RETURN false;
    END IF;
    IF e.step=1 THEN
        RETURN e.process_state='requested' AND e.round=0 AND e.execution_ref='' AND NOT runtime;
    END IF;
    SELECT * INTO prev FROM diagnostic_candidate_verification_events WHERE request_id=e.request_id AND step=e.step-1;
    IF NOT FOUND OR prev.process_state IN ('completed','failed','cancelled','expired','rejected') THEN
        RETURN false;
    END IF;
    calls := diagnostic_candidate_session_model_calls(e.request_id);
    SELECT * INTO r FROM diagnostic_candidate_verification_reviews WHERE request_id=e.request_id ORDER BY seq DESC LIMIT 1;
    ok := CASE e.process_state
        WHEN 'checking_stored_evidence' THEN
            prev.process_state='requested' AND e.round=0 AND e.execution_ref='' AND NOT api
        WHEN 'analysis_ready' THEN
            prev.process_state IN ('checking_stored_evidence','assessing') AND e.round=prev.round AND e.execution_ref='' AND NOT api
            AND r.seq=calls AND r.round=e.round AND r.next IN ('plan_round','await_operator')
        WHEN 'awaiting_approval' THEN
            prev.process_state='analysis_ready' AND e.round=prev.round+1 AND e.execution_ref='' AND NOT runtime
            AND r.next='plan_round' AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_plans p
                WHERE p.request_id=e.request_id AND p.round=e.round AND p.review_seq=r.seq AND p.expires_at>clock_timestamp())
        WHEN 'approved' THEN
            prev.process_state='awaiting_approval' AND e.round=prev.round AND e.execution_ref='' AND NOT runtime
            AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_decisions d
                JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=d.request_id AND p.round=d.round AND p.plan_digest=d.plan_digest
                WHERE d.request_id=e.request_id AND d.round=e.round AND d.decision='approved')
        WHEN 'rejected' THEN
            prev.process_state='awaiting_approval' AND e.round=prev.round AND e.execution_ref='' AND NOT runtime
            AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_decisions d
                JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=d.request_id AND p.round=d.round AND p.plan_digest=d.plan_digest
                WHERE d.request_id=e.request_id AND d.round=e.round AND d.decision='rejected')
        WHEN 'running' THEN
            prev.process_state='approved' AND e.round=prev.round AND NOT api
            AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_executions x
                WHERE x.request_id=e.request_id AND x.round=e.round AND x.run_ref=e.execution_ref AND x.approval_event_id=prev.id)
        WHEN 'evidence_ready' THEN
            prev.process_state='running' AND e.round=prev.round AND e.execution_ref=prev.execution_ref AND NOT api
        WHEN 'assessing' THEN
            e.round=prev.round AND e.execution_ref=prev.execution_ref AND NOT api AND (
                prev.process_state='evidence_ready' OR
                prev.process_state='analysis_ready' AND r.next='await_operator' AND EXISTS (
                    SELECT 1 FROM diagnostic_candidate_verification_round_answers a
                    WHERE a.request_id=e.request_id AND a.review_seq=r.seq))
        WHEN 'completed' THEN
            prev.process_state IN ('checking_stored_evidence','assessing') AND e.round=prev.round
            AND e.execution_ref=prev.execution_ref AND NOT api
            AND r.seq=calls AND r.round=e.round AND r.next='conclude'
            AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_verdicts v
                WHERE v.request_id=e.request_id AND v.result->>'verdict'=e.verdict)
        WHEN 'failed' THEN
            e.round=prev.round AND e.execution_ref=prev.execution_ref AND NOT api
        WHEN 'cancelled' THEN
            e.round=prev.round AND e.execution_ref=prev.execution_ref AND (
                NOT api AND NOT runtime OR
                api AND prev.process_state IN ('requested','checking_stored_evidence','analysis_ready','awaiting_approval','assessing') OR
                runtime AND prev.process_state IN ('approved','running','evidence_ready','assessing'))
            AND (prev.process_state<>'awaiting_approval' OR NOT EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_decisions d
                WHERE d.request_id=e.request_id AND d.round=e.round))
        WHEN 'expired' THEN
            e.round=prev.round AND e.execution_ref=prev.execution_ref AND (
                prev.process_state='awaiting_approval'
                AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_plans p
                    WHERE p.request_id=e.request_id AND p.round=e.round AND p.expires_at<=clock_timestamp())
                AND NOT EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_decisions d
                    WHERE d.request_id=e.request_id AND d.round=e.round)
                OR prev.process_state IN ('analysis_ready','approved','running','evidence_ready','assessing') AND NOT api)
        ELSE false
    END;
    RETURN COALESCE(ok, false);
END;
$$;
