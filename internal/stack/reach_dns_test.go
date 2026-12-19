// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TaraTheStar/gabija/internal/catalog"
)

func TestPorkbunAddressRecord(t *testing.T) {
	env := map[string]string{"PORKBUN_API_KEY": "pk1_a", "PORKBUN_SECRET_API_KEY": "sk1_b"}
	r := &catalog.Reach{Name: "box.example.org", DNS: "porkbun"}

	for name, tc := range map[string]struct {
		existing    string
		wantCreated bool
		wantHeld    string
		wantErr     bool
	}{
		"none yet":      {`{"status":"SUCCESS","records":[]}`, true, "", false},
		"one there":     {`{"status":"SUCCESS","records":[{"id":"1","content":"192.0.2.9"}]}`, false, "192.0.2.9", false},
		"reply unclear": {`{"status":"SUCCESS"}`, false, "", true},
	} {
		var created map[string]string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var body map[string]string
			raw, _ := io.ReadAll(req.Body)
			_ = json.Unmarshal(raw, &body)
			if body["apikey"] != "pk1_a" || body["secretapikey"] != "sk1_b" {
				t.Errorf("%s: keys not sent: %s", name, raw)
			}
			switch req.URL.Path {
			case "/dns/retrieveByNameType/example.org/A/box":
				io.WriteString(w, tc.existing)
			case "/dns/create/example.org":
				created = body
				io.WriteString(w, `{"status":"SUCCESS","id":2}`)
			default:
				t.Errorf("%s: unexpected call %s", name, req.URL.Path)
			}
		}))
		held, err := porkbunAddressRecord(srv.URL, r, env, "203.0.113.7")
		srv.Close()
		if (err != nil) != tc.wantErr || held != tc.wantHeld || (created != nil) != tc.wantCreated {
			t.Errorf("%s: held = %q, created = %v, err = %v", name, held, created, err)
		}
		if tc.wantCreated && (created["name"] != "box" || created["type"] != "A" || created["content"] != "203.0.113.7") {
			t.Errorf("%s: created %v", name, created)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"status":"ERROR","message":"Invalid API key. (001)"}`)
	}))
	defer srv.Close()
	if _, err := porkbunAddressRecord(srv.URL, r, env, "203.0.113.7"); err == nil || !strings.Contains(err.Error(), "Invalid API key") {
		t.Errorf("err = %v", err)
	}
}
