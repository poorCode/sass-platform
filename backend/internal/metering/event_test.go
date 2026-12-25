package metering_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// The Redis enqueuer XADDs call_record and usage_event fields to the stream.
func TestRedisEnqueuer_XAdd(t *testing.T) {
	t.Parallel()
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true})
	// Use a unique stream name per test so the shared Redis is never flushed.
	stream := "metering:test:" + strings.ToLower(ids.Real(""))
	enq := metering.NewRedisEnqueuer(rds, stream, 1000)

	reqID := ids.Real("req_")
	ev := metering.Event{
		CallRecord: metering.CallRecord{
			RequestID:  reqID,
			OrgID:      "org_1",
			ProjectID:  "prj_1",
			APIKeyID:   "key_1",
			Endpoint:   "/v1/chat/completions",
			HTTPStatus: 200,
			Metered:    true,
			RecordedAt: time.Now().UTC(),
		},
		UsageEvent: &metering.UsageEvent{
			RequestID:   reqID,
			InputTokens: 10, OutputTokens: 5, TotalTokens: 15,
			Status:    metering.StatusSuccess,
			EventTime: time.Now().UTC(),
		},
	}
	if err := enq.Enqueue(context.Background(), ev); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// Unmetered event: only call_record field.
	if err := enq.Enqueue(context.Background(), metering.Event{CallRecord: metering.CallRecord{RequestID: "req_x", HTTPStatus: 401}}); err != nil {
		t.Fatalf("Enqueue unmetered: %v", err)
	}

	v, err := rds.DoCtx(context.Background(), "XRANGE", stream, "-", "+")
	if err != nil {
		t.Fatalf("XRANGE: %v", err)
	}
	entries, ok := v.([]any)
	if !ok || len(entries) != 2 {
		t.Fatalf("entries = %v", v)
	}
	first := entries[0].([]any)[1].([]any)
	fields := map[string]string{}
	for i := 0; i+1 < len(first); i += 2 {
		fields[first[i].(string)] = first[i+1].(string)
	}
	var cr metering.CallRecord
	if err := json.Unmarshal([]byte(fields["call_record"]), &cr); err != nil || cr.RequestID != reqID {
		t.Fatalf("call_record = %q (%v)", fields["call_record"], err)
	}
	var ue metering.UsageEvent
	if err := json.Unmarshal([]byte(fields["usage_event"]), &ue); err != nil || ue.TotalTokens != 15 {
		t.Fatalf("usage_event = %q (%v)", fields["usage_event"], err)
	}
	second := entries[1].([]any)[1].([]any)
	if len(second) != 2 {
		t.Fatalf("unmetered event fields = %v", second)
	}
}

func TestRedisEnqueuer_NilRedis(t *testing.T) {
	t.Parallel()
	enq := metering.NewRedisEnqueuer(nil, "", 0)
	if err := enq.Enqueue(context.Background(), metering.Event{}); err != metering.ErrNoRedis {
		t.Fatalf("err = %v, want ErrNoRedis", err)
	}
	var n metering.NoopEnqueuer
	if err := n.Enqueue(context.Background(), metering.Event{}); err != nil {
		t.Fatalf("noop err = %v", err)
	}
}
