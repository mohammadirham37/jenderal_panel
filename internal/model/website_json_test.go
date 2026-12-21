package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// The deploy webhook secret is shown once when generated; website payloads
// must only say whether a webhook is enabled.
func TestWebsiteJSONOmitsWebhookSecret(t *testing.T) {
	out, err := json.Marshal(Website{DeployWebhookToken: "top-secret-value", DeployWebhookEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "top-secret-value") {
		t.Fatalf("website JSON leaks the webhook secret: %s", out)
	}
	if !strings.Contains(string(out), `"deploy_webhook_enabled":true`) {
		t.Fatalf("website JSON misses deploy_webhook_enabled: %s", out)
	}
}
