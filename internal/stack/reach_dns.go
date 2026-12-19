// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/TaraTheStar/gabija/internal/catalog"
)

// ddclient changes an address record and will not make one, so the first
// record would be the household's to add by hand at the DNS company. They
// have given the box the keys; gabija makes it for them.

// addressRecords says how to make the first address record at each DNS
// company, by the name [reach] dns gives it.
//
// Each returns what the record held when it was looked at, "" when it had
// to be made.
var addressRecords = map[string]func(api string, r *catalog.Reach, env map[string]string, address string) (held string, err error){
	"porkbun": porkbunAddressRecord,
}

// addressAPI is where each company's API is; tests call the functions with
// a server of their own.
var addressAPI = map[string]string{"porkbun": "https://api.porkbun.com/api/json/v3"}

func porkbunAddressRecord(api string, r *catalog.Reach, env map[string]string, address string) (string, error) {
	sub, domain := r.Split()
	call := func(path string, fields map[string]string) (map[string]json.RawMessage, error) {
		body := map[string]string{"apikey": env["PORKBUN_API_KEY"], "secretapikey": env["PORKBUN_SECRET_API_KEY"]}
		for k, v := range fields {
			body[k] = v
		}
		raw, _ := json.Marshal(body)
		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Post(api+path, "application/json", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		reply, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var out map[string]json.RawMessage
		if err := json.Unmarshal(reply, &out); err != nil {
			return nil, fmt.Errorf("porkbun answered %s with something other than its API's reply", resp.Status)
		}
		var status, message string
		_ = json.Unmarshal(out["status"], &status)
		_ = json.Unmarshal(out["message"], &message)
		if status != "SUCCESS" {
			return nil, fmt.Errorf("porkbun: %s", message)
		}
		return out, nil
	}

	found, err := call("/dns/retrieveByNameType/"+domain+"/A/"+sub, nil)
	if err != nil {
		return "", err
	}
	var records []struct {
		Content string `json:"content"`
	}
	// Anything but a plain empty list is taken as "there is one": a second
	// record for the name would have half its visitors sent astray.
	if err := json.Unmarshal(found["records"], &records); err != nil {
		return "", fmt.Errorf("porkbun's list of records for %s could not be read", r.Name)
	}
	if len(records) > 0 {
		return records[0].Content, nil
	}
	_, err = call("/dns/create/"+domain, map[string]string{"name": sub, "type": "A", "content": address, "ttl": "600"})
	return "", err
}
