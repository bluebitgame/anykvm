package gamestream

import (
	"fmt"
	"net/url"
	"testing"

	"anykvm/internal/capture"
)

func TestDefaultTargetLaunchAndResume(t *testing.T) {
	s := testServer(t)
	s.cfg.OnStreamStart = func(int, capture.VideoStreamOptions) error { return nil }
	c := pairClient(t, s)
	client := tlsClient(t, s, &c.cert)
	for _, tc := range []struct {
		app      string
		explicit bool
		want     int
	}{
		{"", false, 0}, {fmt.Sprint(s.apps[1].ID), true, 1},
	} {
		q := url.Values{"rikey": {"00000000000000000000000000000000"}, "rikeyid": {"1"}}
		if tc.explicit {
			q.Set("appid", tc.app)
		}
		if reply := getReply(t, client, secureURL(s), "/launch", q); reply.Code != 200 {
			t.Fatalf("launch: %+v", reply)
		}
		if x := s.currentSession(); x == nil || x.machine != tc.want {
			t.Fatalf("launch selected %+v, want %d", x, tc.want)
		}
		q.Set("rikey", "11111111111111111111111111111111")
		q.Del("appid")
		if reply := getReply(t, client, secureURL(s), "/resume", q); reply.Code != 200 {
			t.Fatalf("resume: %+v", reply)
		}
		if x := s.currentSession(); x == nil || x.machine != tc.want {
			t.Fatal("resume changed target")
		}
		if reply := getReply(t, client, secureURL(s), "/cancel", nil); reply.Code != 200 {
			t.Fatalf("cancel: %+v", reply)
		}
	}
	for _, id := range []string{"", "unknown", "-1"} {
		if reply := getReply(t, client, secureURL(s), "/launch", url.Values{"appid": {id}}); reply.Code != 404 {
			t.Fatalf("explicit invalid app %q: %+v", id, reply)
		}
	}
	s.cfg.CurrentTarget = func() int { return 1 }
	q := url.Values{"rikey": {"00000000000000000000000000000000"}, "rikeyid": {"1"}}
	if reply := getReply(t, client, secureURL(s), "/launch", q); reply.Code != 200 {
		t.Fatalf("current launch: %+v", reply)
	}
	if x := s.currentSession(); x == nil || x.machine != 1 {
		t.Fatal("launch did not select current target")
	}
}
