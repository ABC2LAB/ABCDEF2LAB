package main

// 저장소의 public.llm_records만 읽는다. 쓰기·호출자 SQL·스키마 탐색은 이 도구에 두지 않는다.
const listSQL = `SELECT COALESCE(task_id,''),count(*),COALESCE(min(ts),pg_catalog.to_timestamp(0)),COALESCE(max(ts),pg_catalog.to_timestamp(0))
FROM public.llm_records GROUP BY 1 ORDER BY 4 DESC LIMIT $1`

const countSQL = `SELECT count(*) FROM public.llm_records WHERE COALESCE(task_id,'')=$1`

const recordsSQL = `SELECT id,COALESCE(ts,pg_catalog.to_timestamp(0)),COALESCE(model,''),COALESCE(profile_name,''),COALESCE(session_id,''),COALESCE(worker,''),
COALESCE(latency_ms,0),COALESCE(input_tokens,0),COALESCE(output_tokens,0),COALESCE(status,''),COALESCE(error,''),
COALESCE(request_body,''),COALESCE(response_body,'')
FROM public.llm_records WHERE COALESCE(task_id,'')=$1 ORDER BY id`
