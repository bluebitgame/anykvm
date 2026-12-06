package gamestream

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Launch negotiation alone exercises installed client policy without PLAY,
// desktop capture, input injection or cancelling any pre-existing session.
func verifyInstalledShortcutPolicy(t *testing.T, s *Server, client *http.Client, appID int) {
	t.Helper()
	for _, agent := range []string{"Moonlight/1 CFNetwork/3896.200.61 Darwin/27.2.0", "AnyKVMShortcutProbe/1"} {
		q := url.Values{"appid": {fmt.Sprint(appID)}, "rikey": {strings.Repeat("01", 16)}, "rikeyid": {"1"}}
		r, err := http.NewRequest(http.MethodGet, secureURL(s)+"/launch?"+q.Encode(), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("User-Agent", agent)
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		var reply wireReply
		err = xml.NewDecoder(response.Body).Decode(&reply)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if reply.Code == 409 {
			t.Skip("installed service has an active client; leave it untouched")
		}
		if reply.Code != 200 {
			t.Fatalf("installed policy launch: %d", reply.Code)
		}
		cancel := getReply(t, client, secureURL(s), "/cancel", nil)
		if cancel.Code != 200 {
			t.Fatalf("temporary launch cleanup: %d", cancel.Code)
		}
		t.Logf("Installed launch policy probe passed for User-Agent %q; no PLAY or input sent", agent)
	}
}
