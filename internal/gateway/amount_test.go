package gateway

import (
	"encoding/json"
	"testing"
)

func TestReportedAmount(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
		ok   bool
	}{
		{`{"id":"x","amount":150000,"status":"SUCCESS"}`, 150000, true},
		{`{"amount":150000.00}`, 150000, true},
		{`{"amount":"150000"}`, 150000, true},
		{`{"status":"PAID"}`, 0, false},
		{``, 0, false},
	}
	for _, c := range cases {
		got, ok := ReportedAmount(json.RawMessage(c.raw))
		if got != c.want || ok != c.ok {
			t.Errorf("ReportedAmount(%s) = %d,%v; mau %d,%v", c.raw, got, ok, c.want, c.ok)
		}
	}
}
