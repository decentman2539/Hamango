package observability

import (
	"context"
	"encoding/json"
	"time"
)

type KeyCall struct {
	KeyID  int64  `json:"keyId"`
	At     int64  `json:"at"`
	Route  string `json:"route"`
	Status int    `json:"status"`
	Result string `json:"result"`
}

type KeyPage struct {
	Items []KeyCall `json:"items"`
	Next  int64     `json:"next,omitempty"`
}
type keyUse struct{ user, id int64 }

func TrackKey(ctx context.Context, user, id int64) {
	if t := traceOf(ctx); t != nil && user > 0 && id > 0 {
		t.key = keyUse{user, id}
	}
}

// RecentKeyCalls reads only the newest entries for the listed keys. An
// indexed lookup per key avoids ranking an account's entire 90-day history.
func RecentKeyCalls(ctx context.Context, user int64, ids []int64) (map[int64][]KeyCall, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	a, err := readActivity()
	if err != nil {
		return nil, err
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := a.reads.QueryContext(ctx, `SELECT c.key_id,c.at,c.route,c.status,c.result
 FROM json_each(?) AS k CROSS JOIN api_key_calls AS c
 WHERE c.id IN (SELECT id FROM api_key_calls WHERE owner=? AND key_id=k.value AND at>=?
 ORDER BY at DESC,id DESC LIMIT 20) ORDER BY c.at DESC,c.id DESC`, string(keys), user, time.Now().Add(-retention).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	recent := make(map[int64][]KeyCall, len(ids))
	for rows.Next() {
		var c KeyCall
		if err := rows.Scan(&c.KeyID, &c.At, &c.Route, &c.Status, &c.Result); err != nil {
			return nil, err
		}
		recent[c.KeyID] = append(recent[c.KeyID], c)
	}
	return recent, rows.Err()
}

// Scope the cursor and rows to the authenticated owner, even after revocation.
// IDs break ties between calls completed in the same millisecond.
func ReadKeyCalls(ctx context.Context, user, key, before, from, until int64, limit int) (KeyPage, error) {
	a, err := readActivity()
	if err != nil {
		return KeyPage{}, err
	}
	now := time.Now()
	from = max(from, now.Add(-retention).UnixMilli())
	if until == 0 {
		until = now.UnixMilli() + 1
	}
	q := "SELECT id,key_id,at,route,status,result FROM api_key_calls WHERE owner=? AND at>=? AND at<?"
	args := []any{user, from, until}
	if key != 0 {
		q += " AND key_id=?"
		args = append(args, key)
	}
	if before != 0 {
		q += " AND (at,id)<(SELECT at,id FROM api_key_calls WHERE owner=? AND id=?)"
		args = append(args, user, before)
	}
	rows, err := a.reads.QueryContext(ctx, q+" ORDER BY at DESC,id DESC LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return KeyPage{}, err
	}
	defer rows.Close()
	page := KeyPage{Items: []KeyCall{}}
	var last int64
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = last
			break
		}
		var c KeyCall
		if err := rows.Scan(&last, &c.KeyID, &c.At, &c.Route, &c.Status, &c.Result); err != nil {
			return KeyPage{}, err
		}
		page.Items = append(page.Items, c)
	}
	return page, rows.Err()
}
