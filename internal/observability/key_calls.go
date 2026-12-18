package observability

import "context"

// KeyCall contains the matched pattern only. Never retain request URLs or credentials.
type KeyCall struct {
	At     int64  `json:"at"`
	Route  string `json:"route"`
	Status int    `json:"status"`
	Result string `json:"result"`
}

type keyCalls struct {
	calls      [20]KeyCall
	next, size int
}

func (k *keyCalls) add(call KeyCall) {
	k.calls[k.next] = call
	k.next = (k.next + 1) % len(k.calls)
	k.size = min(k.size+1, len(k.calls))
}

// TrackKey associates a successfully authenticated request with its bounded
// history. An in-flight response after revocation only updates the detached ring.
func TrackKey(ctx context.Context, id int64) {
	l, t := current.Load(), traceOf(ctx)
	if l == nil || t == nil || id == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil {
		l.keys = make(map[int64]*keyCalls)
	}
	if l.keys[id] == nil {
		l.keys[id] = &keyCalls{}
	}
	t.key = l.keys[id]
}

func RecentKeyCalls(id int64) []KeyCall {
	l := current.Load()
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	k := l.keys[id]
	if k == nil {
		return nil
	}
	calls := make([]KeyCall, k.size)
	for i := range calls {
		calls[i] = k.calls[(k.next+len(k.calls)-1-i)%len(k.calls)]
	}
	return calls
}

func ForgetKey(id int64) {
	if l := current.Load(); l != nil {
		l.mu.Lock()
		delete(l.keys, id)
		l.mu.Unlock()
	}
}
