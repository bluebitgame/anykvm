package gamestream

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// Explicit opt-in: pairs a temporary client with the installed service and
// removes that client's authorization afterward. Streaming additionally requires
// ANYKVM_SERVICE_VIDEO_OUTPUT, which writes the received H.264 diagnostic stream.
// ANYKVM_SERVICE_ASSET_OUTPUT saves actual app covers without starting a stream;
// ANYKVM_SERVICE_ASSET_PLATFORM optionally asserts their expected platform.
func TestInstalledServiceWebPairing(t *testing.T) {
	path := os.Getenv("ANYKVM_SERVICE_PAIRING_CONFIG")
	if path == "" {
		t.Skip("requires installed service configuration")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Name          string `yaml:"name"`
		AdminPassword string `yaml:"admin_password"`
		Web           struct{ Username, Password string }
		GameStream    struct {
			Addr string `yaml:"addr"`
			Mode string `yaml:"mode"`
		} `yaml:"gamestream"`
	}
	if err = yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.AdminPassword == "" {
		t.Fatal("administrator password must be configured")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer transport.CloseIdleConnections()
	web := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	request := func(method, path, user, password, body string) (int, []byte, error) {
		r, e := http.NewRequest(method, "https://127.0.0.1:8443/settings/gamestream/"+path, strings.NewReader(body))
		if e != nil {
			return 0, nil, e
		}
		if user != "" {
			r.SetBasicAuth(user, password)
		}
		if method == "POST" {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-AnyKVM-Pairing", "1")
		}
		response, e := web.Do(r)
		if e != nil {
			return 0, nil, e
		}
		defer response.Body.Close()
		data, e := io.ReadAll(response.Body)
		return response.StatusCode, data, e
	}
	for _, credentials := range [][2]string{{"", ""}, {cfg.Web.Username, cfg.Web.Password}} {
		code, _, err := request("GET", "pin", credentials[0], credentials[1], "")
		if err != nil || code != 401 {
			t.Fatalf("unauthorized access: status=%d error=%v", code, err)
		}
	}
	code, body, err := request("GET", "", "admin", cfg.AdminPassword, "")
	if err != nil || code != 200 || !bytes.Contains(body, []byte("Moonlight PIN")) {
		t.Fatalf("administrator UI: status=%d error=%v", code, err)
	}
	operator := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			code, body, err := request("GET", "pin", "admin", cfg.AdminPassword, "")
			if err != nil || code != 200 {
				operator <- fmt.Errorf("poll status %d: %v", code, err)
				return
			}
			var pending webPINRequest
			if json.Unmarshal(body, &pending) == nil && pending.ID != "" {
				payload, _ := json.Marshal(map[string]string{"id": pending.ID, "pin": "1234"})
				code, _, err = request("POST", "pin", "admin", cfg.AdminPassword, string(payload))
				if err != nil || code != 204 {
					operator <- fmt.Errorf("submit status %d: %v", code, err)
					return
				}
				operator <- nil
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		operator <- fmt.Errorf("no pending pairing request")
	}()
	httpAddr, httpsAddr, err := ListenerAddressesForMode(cfg.GameStream.Addr, cfg.GameStream.Mode)
	if err != nil {
		t.Fatal(err)
	}
	_, httpText, _ := net.SplitHostPort(httpAddr)
	_, httpsText, _ := net.SplitHostPort(httpsAddr)
	httpPort, _ := strconv.Atoi(httpText)
	httpsPort, _ := strconv.Atoi(httpsText)
	expectedName := strings.TrimSpace(cfg.Name)
	if expectedName == "" {
		expectedName = "AnyKVM"
	}
	s := &Server{cfg: Config{Name: expectedName}, httpPort: httpPort, httpsPort: httpsPort, rtspPort: httpPort + 21}
	if cfg.GameStream.Mode == "singleport" {
		s.rtspPort = httpPort
	}
	if info := getReply(t, http.DefaultClient, plainURL(s), "/serverinfo", nil); info.Hostname != expectedName {
		t.Fatalf("advertised hostname=%q want=%q", info.Hostname, expectedName)
	}
	pageRequest, err := http.NewRequest(http.MethodGet, "https://127.0.0.1:8443/", nil)
	if err != nil {
		t.Fatal(err)
	}
	pageRequest.SetBasicAuth(cfg.Web.Username, cfg.Web.Password)
	pageResponse, err := web.Do(pageRequest)
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(pageResponse.Body)
	pageResponse.Body.Close()
	if err != nil || pageResponse.StatusCode != 200 || !bytes.Contains(page, []byte("<title>"+html.EscapeString(expectedName)+"</title>")) {
		t.Fatalf("Web shared name response: status=%d error=%v", pageResponse.StatusCode, err)
	}
	t.Logf("installed_service_GameStream_and_Web_name=%q", expectedName)
	client := pairClient(t, s)
	if err := <-operator; err != nil {
		t.Fatal(err)
	}
	s.cert = tls.Certificate{Certificate: [][]byte{client.serverCert.Raw}}
	secure := tlsClient(t, s, &client.cert)
	defer func() {
		reply := getReply(t, secure, secureURL(s), "/unpair", nil)
		if reply.Code != 200 {
			t.Errorf("temporary client cleanup: %d", reply.Code)
		}
	}()
	reply := getReply(t, secure, secureURL(s), "/applist", nil)
	if reply.Code != 200 {
		t.Fatalf("paired client authorization: %d", reply.Code)
	}
	if output := os.Getenv("ANYKVM_SERVICE_ASSET_OUTPUT"); output != "" {
		for _, app := range reply.Apps {
			verifyInstalledServiceAsset(t, s, secure, app.ID, app.Title, output)
		}
	}
	if output := os.Getenv("ANYKVM_SERVICE_VIDEO_OUTPUT"); output != "" {
		if len(reply.Apps) == 0 {
			t.Fatal("installed service has no capture targets")
		}
		app := reply.Apps[0].ID
		if name := os.Getenv("ANYKVM_SERVICE_TARGET_NAME"); name != "" {
			app = 0
			for _, candidate := range reply.Apps {
				if candidate.Title == name {
					app = candidate.ID
					break
				}
			}
			if app == 0 {
				t.Fatalf("requested service Target %q not found", name)
			}
		}
		verifyInstalledServiceVideo(t, s, secure, app, output)
	}
	if os.Getenv("ANYKVM_SERVICE_SHORTCUT_PROBE") == "1" {
		if len(reply.Apps) == 0 {
			t.Fatal("installed service has no targets")
		}
		verifyInstalledShortcutPolicy(t, s, secure, reply.Apps[0].ID)
	}
	if os.Getenv("ANYKVM_SERVICE_OPUS_FIXTURE") == "1" {
		verifyInstalledServiceOpus(t, s, secure, cfg.AdminPassword, path)
	}
	t.Log("Installed service: anonymous/viewer rejected; administrator UI and PIN submission passed; complete encrypted pairing and paired app-list access passed")
}
