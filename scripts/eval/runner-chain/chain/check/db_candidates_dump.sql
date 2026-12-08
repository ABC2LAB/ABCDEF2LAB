-- 설치를 내리기 전에 받아 두는 것(SELECT만, 12/8 사용자): 그 작업의 후보(종류 칸·주장 요청·가리킨 호출)와
-- 제품이 근거로 골라 저장한 관찰(계정 귀속·값 주인 기록이 source에 들어 있다). 한 줄에 JSON 하나.
-- 후보 payload의 evidence(대상 응답 글)는 크고 여기서 필요 없어 뺀다. psql 변수: task
\pset format unaligned
\pset tuples_only on
select json_build_object('kind', 'candidate', 'id', n.id,
         'candidate', (n.payload->'diagnostic_candidate_v1') - 'evidence' - 'summary' - 'remediation' - 'severity_rationale')
  from exploration_nodes n join tasks t on t.exploration_id = n.exploration_id
 where t.id = :task and n.origin = 'e2_diagnostic_candidate_v1' and n.kind = 'fact' and n.payload ? 'diagnostic_candidate_v1'
 order by n.id;
select json_build_object('kind', 'stored_observation', 'id', o.id, 'run_ref', o.run_ref, 'call_ref', o.call_ref,
         'attempt_ref', o.attempt_ref, 'recorded_at', o.recorded_at, 'source', o.source)
  from diagnostic_candidate_observations_v2 o where o.task_id = :task order by o.id;
select json_build_object('kind', 'review_execution', 'candidate_id', q.candidate_id, 'request_id', x.request_id,
         'followup_task_id', x.followup_task_id, 'run_ref', x.run_ref, 'access_class', x.access_class,
         'direct_object_reference', x.direct_object_reference, 'policy_choice', x.policy_choice, 'policy_origin', x.policy_origin,
         'read_direction', x.read_direction, 'owner_account_label', x.owner_account_label, 'cross_account_label', x.cross_account_label)
  from diagnostic_candidate_access_review_executions x
  join diagnostic_candidate_verification_requests q on q.id = x.request_id
 where q.task_id = :task order by x.request_id;
