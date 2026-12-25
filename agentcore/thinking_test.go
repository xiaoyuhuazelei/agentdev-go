package agentcore

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 验证 thinking 开关: 默认请求体带 thinking: disabled, 开启后不带该字段
func TestThinkingSwitchInRequestBody(t *testing.T) {
	for _, thinking := range []bool{false, true} {
		name := "默认关闭"
		if thinking {
			name = "开启思考"
		}
		t.Run(name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, textReply("ok"))
			}))
			defer srv.Close()

			m := &DeepSeekModel{APIKey: "t", BaseURL: srv.URL, Client: srv.Client(), Thinking: thinking}
			s := NewSession(m, nil)
			s.Verbose = false
			if _, err := s.Ask(context.Background(), "hi"); err != nil {
				t.Fatal(err)
			}
			v, ok := got["thinking"]
			if thinking {
				if ok {
					t.Errorf("开启思考时不应再发 thinking 字段, 实际: %v", v)
				}
				return
			}
			obj, ok := v.(map[string]any)
			if !ok || obj["type"] != "disabled" {
				t.Errorf("默认应带 thinking: {type: disabled}, 实际: %v", v)
			}
		})
	}
}

func TestTruthy(t *testing.T) {
	for _, s := range []string{"1", "true", "TRUE", " yes ", "on"} {
		if !truthy(s) {
			t.Errorf("%q 应识别为真", s)
		}
	}
	for _, s := range []string{"", "0", "false", "off", "no", "abc"} {
		if truthy(s) {
			t.Errorf("%q 应识别为假", s)
		}
	}
}
