package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/models"
)

func TestXiaoxiaoDoesNotApplyHistoricalOutputCeiling(t *testing.T) {
	contract := dispatchContract{MaxOutputTokens: 4096, DefaultOutputTokens: 1024}
	for _, supplied := range []string{"", "8192", "65536"} {
		body := map[string]json.RawMessage{"stream": json.RawMessage("true")}
		if supplied != "" {
			body["max_tokens"] = json.RawMessage(supplied)
		}
		capped, err := applyPlatformTextOutputLimits(models.XiaoxiaoCatalogScope, TextOpenAI, body, contract)
		if err != nil || capped || string(body["max_tokens"]) != supplied {
			t.Fatalf("requested %q: capped=%v body=%s err=%v", supplied, capped, body["max_tokens"], err)
		}
	}
}
