package casebundle_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	casebundle "github.com/894x/llm-test-studio/data/cases"
	suitebundle "github.com/894x/llm-test-studio/data/suites"
	"github.com/894x/llm-test-studio/internal/application/casecatalog"
	"github.com/894x/llm-test-studio/internal/application/suitecatalog"
	"github.com/894x/llm-test-studio/internal/casecodec"
	"github.com/894x/llm-test-studio/internal/credentials"
	"github.com/894x/llm-test-studio/internal/domain"
	"github.com/894x/llm-test-studio/internal/protocol"
	"github.com/894x/llm-test-studio/internal/protocols"
	"github.com/894x/llm-test-studio/internal/testspec"
)

var (
	probeStartPattern  = regexp.MustCompile(`<probe_start>([0-9a-f]+)</probe_start>`)
	probeMiddlePattern = regexp.MustCompile(`<probe_middle>([0-9a-f]+)</probe_middle>`)
	probeEndPattern    = regexp.MustCompile(`<probe_end>([0-9a-f]+)</probe_end>`)
)

func TestKimiDatabaoCasesAndSuitesThroughHTTP(t *testing.T) {
	paths, err := fs.Glob(casebundle.Bundle, "kimi-databao/*/case.json")
	if err != nil || len(paths) != 32 {
		t.Fatalf("databao case count = %d, err = %v; want 32", len(paths), err)
	}

	for _, path := range paths {
		raw, err := fs.ReadFile(casebundle.Bundle, path)
		if err != nil {
			t.Fatal(err)
		}
		item, err := casecodec.DecodeFilesystemCase(path, raw)
		if err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if !item.Enabled || item.Default || item.ExecutionMode != domain.CaseExecutionAutomatic {
			t.Fatalf("unexpected policy flags on %s: enabled=%t default=%t mode=%s",
				item.Key, item.Enabled, item.Default, item.ExecutionMode)
		}
		if strings.TrimSpace(item.Description) == "" {
			t.Fatalf("missing schema v3 description on %s", item.Key)
		}

		for _, proto := range item.Protocols() {
			spec, err := item.SpecFor(proto)
			if err != nil {
				t.Fatalf("spec %s/%s: %v", item.Key, proto, err)
			}
			if spec.Workflow != nil && spec.Workflow.Mode == "sequence" && !spec.UsesSequenceControls() {
				t.Fatalf("%s/%s sequence must opt into per-step timeout controls", item.Key, proto)
			}
			faults := databaoFaultsFor(item.Key)
			for _, fault := range faults {
				t.Run(item.Key+"/"+string(proto)+"/"+fault, func(t *testing.T) {
					result := executeDatabaoFixture(t, spec, proto, item.Key, fault)
					wantPass := fault == "valid" || fault == "valid_header_only"
					gotPass := result.Verdict.Status == testspec.VerdictPassed
					if gotPass != wantPass {
						t.Fatalf("verdict = %s, want passed = %t; issues = %+v; assertions = %+v",
							result.Verdict.Status, wantPass, result.Observation.Issues, result.Verdict.Assertions)
					}
				})
			}
		}
	}

	verifyDatabaoSuiteProfiles(t)
}

func verifyDatabaoSuiteProfiles(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	cases, err := casecatalog.New(casecatalog.Options{
		Builtin:  casebundle.Bundle,
		UserRoot: filepath.Join(root, "cases"),
	})
	if err != nil {
		t.Fatal(err)
	}
	suites, err := suitecatalog.New(suitecatalog.Options{
		Builtin:  suitebundle.Bundle,
		UserRoot: filepath.Join(root, "suites"),
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := suites.Entries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	caseEntries, err := cases.Entries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	validCases := make(map[string]domain.TestCase, len(caseEntries))
	for _, entry := range caseEntries {
		validCases[entry.TestCase.ID] = entry.TestCase
	}

	expectedSuites := map[string]int{
		"databao.connectivity":             2,
		"databao.standard-admission":       9,
		"databao.k31-pro.capability":       18,
		"databao.chat.thinking":            2,
		"databao.complete":                 31,
		"databao.messages.protocol-cache":  6,
		"databao.messages.thinking":        2,
		"databao.messages.complete":        8,
		"databao.responses.protocol-cache": 6,
		"databao.responses.thinking":       2,
		"databao.responses.complete":       8,
	}
	found := make(map[string]int, len(expectedSuites))
	for _, entry := range entries {
		if _, wanted := expectedSuites[entry.Suite.Key]; !wanted {
			continue
		}
		found[entry.Suite.Key] = len(entry.Suite.Cases)
		for _, ref := range entry.Suite.Cases {
			tc, ok := validCases[ref.CaseID]
			if !ok || !tc.SupportsProtocol(entry.Suite.Protocol) {
				t.Fatalf("suite %s references invalid case %s", entry.Suite.Key, ref.CaseID)
			}
		}
	}
	for key, wantCount := range expectedSuites {
		if found[key] != wantCount {
			t.Fatalf("suite %s case count = %d, want %d", key, found[key], wantCount)
		}
	}
}

func databaoFaultsFor(caseKey string) []string {
	faults := []string{"valid", "corrupt_contract"}
	if strings.HasPrefix(caseKey, "databao.cache.ttl_write") {
		faults = append(faults, "valid_header_only", "partial_cache_hit")
	}
	switch caseKey {
	case "databao.admission.instruction_check",
		"databao.k31.tool_choice",
		"databao.messages.tool_closed_loop",
		"databao.responses.tool_thinking",
		"databao.thinking.strict_alignment":
		faults = append(faults, "permissive_200")
	}
	return faults
}

type databaoFixtureServer struct {
	t          *testing.T
	protocol   domain.Protocol
	caseKey    string
	fault      string
	step       int
	cacheStore map[string]int
}

func executeDatabaoFixture(
	t *testing.T,
	spec testspec.Spec,
	proto domain.Protocol,
	caseKey string,
	fault string,
) testspec.Result {
	t.Helper()
	fixture := &databaoFixtureServer{
		t:          t,
		protocol:   proto,
		caseKey:    caseKey,
		fault:      fault,
		cacheStore: make(map[string]int),
	}
	server := httptest.NewServer(http.HandlerFunc(fixture.handle))
	defer server.Close()

	lease, err := credentials.NewTemporaryLease([]byte("local-databao-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	client, err := protocols.NewClient(
		protocols.NewRegistry(),
		lease,
		domain.ChannelSnapshot{
			EntityRevisionRef: domain.EntityRevisionRef{
				ID:       "00000000-0000-4000-8000-000000000099",
				Revision: 1,
			},
			Name:              "local databao fixture",
			Protocol:          proto,
			BaseURL:           server.URL,
			UpstreamModelName: "kimi-k3.1-pro",
		},
		server.Client().Transport,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	result, err := client.Execute(context.Background(), protocols.Execution{
		Spec: spec,
		Random: testspec.RandomContext{
			Seed:            894,
			ExecutionItemID: caseKey,
			MemberID:        string(proto),
			Iteration:       1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *databaoFixtureServer) handle(w http.ResponseWriter, r *http.Request) {
	currentStep := f.step
	f.step++

	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("decode request body: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if body["model"] != "kimi-k3.1-pro" {
		f.t.Errorf("bound model = %v, want kimi-k3.1-pro", body["model"])
	}

	if f.fault != "permissive_200" && f.shouldReject400(body) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		errPayload := map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    "invalid_request_error",
				"message": "request rejected by Kimi K3.1 V6 contract validation",
			},
		}
		_ = json.NewEncoder(w).Encode(errPayload)
		return
	}

	switch f.protocol {
	case domain.ProtocolOpenAIChat:
		f.respondChat(w, body, currentStep)
	case domain.ProtocolAnthropicMessages:
		f.respondMessages(w, body, currentStep)
	case domain.ProtocolOpenAIResponses:
		f.respondResponses(w, body, currentStep)
	default:
		f.t.Fatalf("unsupported protocol %s", f.protocol)
	}
}

func (f *databaoFixtureServer) shouldReject400(body map[string]any) bool {
	switch f.protocol {
	case domain.ProtocolOpenAIChat:
		if msgs, ok := body["messages"].([]any); ok && len(msgs) >= 2 {
			first, _ := msgs[0].(map[string]any)
			second, _ := msgs[1].(map[string]any)
			if first["role"] == "user" && second["role"] == "tool" {
				return true
			}
		}
		if effort, exists := body["reasoning_effort"]; exists {
			if _, ok := effort.(string); !ok {
				return true
			}
		}
		if thinking, exists := body["thinking"]; exists {
			tm, ok := thinking.(map[string]any)
			if !ok || (tm["type"] != "enabled" && tm["type"] != "disabled") {
				return true
			}
		}
		if tc, exists := body["tool_choice"]; exists {
			switch val := tc.(type) {
			case string:
				if val != "auto" && val != "none" && val != "required" {
					return true
				}
			case map[string]any:
				if val["type"] == "function" {
					if tm, ok := body["thinking"].(map[string]any); ok && tm["type"] == "enabled" {
						return true
					}
				}
			}
		}
	case domain.ProtocolAnthropicMessages:
		if tc, exists := body["tool_choice"]; exists {
			tm, ok := tc.(map[string]any)
			if !ok {
				return true
			}
			kind, _ := tm["type"].(string)
			if kind != "auto" && kind != "any" && kind != "tool" && kind != "none" {
				return true
			}
			if kind == "tool" {
				if th, ok := body["thinking"].(map[string]any); ok && th["type"] == "enabled" {
					return true
				}
			}
		}
		if thinking, exists := body["thinking"]; exists {
			th, ok := thinking.(map[string]any)
			if !ok {
				return true
			}
			kind, _ := th["type"].(string)
			if kind != "enabled" && kind != "disabled" {
				return true
			}
			if kind == "disabled" && th["budget_tokens"] != nil {
				return true
			}
			if kind == "enabled" {
				budget, hasBudget := th["budget_tokens"].(float64)
				maxTok, hasMax := body["max_tokens"].(float64)
				if hasBudget && hasMax && budget >= maxTok {
					return true
				}
			}
		}
	case domain.ProtocolOpenAIResponses:
		if items, ok := body["input"].([]any); ok {
			for _, raw := range items {
				im, ok := raw.(map[string]any)
				if !ok {
					return true
				}
				if kind, hasType := im["type"].(string); !hasType || kind == "message" {
					role, _ := im["role"].(string)
					if role != "user" && role != "assistant" && role != "developer" {
						return true
					}
				}
			}
		}
		if tc, exists := body["tool_choice"]; exists {
			switch val := tc.(type) {
			case string:
				if val != "auto" {
					return true
				}
			case map[string]any:
				if val["type"] == "function" && body["reasoning"] != nil {
					return true
				}
			}
		}
		if reasoning, exists := body["reasoning"]; exists {
			if reasoning == nil {
				return true
			}
			rm, ok := reasoning.(map[string]any)
			if !ok {
				return true
			}
			if rawEffort, hasEffort := rm["effort"]; hasEffort {
				if _, ok := rawEffort.(string); !ok {
					return true
				}
			}
		}
	}
	return false
}

func (f *databaoFixtureServer) applyCacheAccounting(
	w http.ResponseWriter,
	prefix string,
	ttl string,
) (writeTokens int, readTokens int, hasCache bool) {
	if prefix == "" || len(prefix) < 1000 {
		return 0, 0, false
	}
	if prev, seen := f.cacheStore[prefix]; seen {
		read := prev
		if f.fault == "partial_cache_hit" {
			read = 5376
		} else if f.fault == "corrupt_contract" {
			read = 0
		}
		w.Header().Set(protocol.MSHCacheWriteHeader5m, "0")
		w.Header().Set(protocol.MSHCacheWriteHeader1h, "0")
		return 0, read, true
	}
	written := 11008
	f.cacheStore[prefix] = written
	if ttl == "1h" {
		w.Header().Set(protocol.MSHCacheWriteHeader5m, "0")
		w.Header().Set(protocol.MSHCacheWriteHeader1h, strconv.Itoa(written))
	} else {
		w.Header().Set(protocol.MSHCacheWriteHeader5m, strconv.Itoa(written))
		w.Header().Set(protocol.MSHCacheWriteHeader1h, "0")
	}
	return written, 0, true
}

func extractChatPromptAndSystem(body map[string]any) (userText string, sysText string, dynamicTool string) {
	msgs, _ := body["messages"].([]any)
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		role, _ := m["role"].(string)
		switch role {
		case "system":
			if s, ok := m["content"].(string); ok && len(s) > len(sysText) {
				sysText = s
			}
			if tools, ok := m["tools"].([]any); ok && len(tools) > 0 {
				t0, _ := tools[0].(map[string]any)
				fn, _ := t0["function"].(map[string]any)
				dynamicTool, _ = fn["name"].(string)
			}
		case "user":
			switch c := m["content"].(type) {
			case string:
				userText = c
			case []any:
				for _, part := range c {
					pm, _ := part.(map[string]any)
					if pm["type"] == "video_url" {
						userText += "[VIDEO]"
					}
					if s, ok := pm["text"].(string); ok {
						userText += s
					}
				}
			}
		}
	}
	return userText, sysText, dynamicTool
}

func (f *databaoFixtureServer) respondChat(w http.ResponseWriter, body map[string]any, step int) {
	stream := body["stream"] == true
	userText, sysText, dynamicTool := extractChatPromptAndSystem(body)

	ttl := "5m"
	if opts, ok := body["prompt_cache_options"].(map[string]any); ok {
		if t, ok := opts["ttl"].(string); ok && t != "" {
			ttl = t
		}
	}
	writeTok, readTok, hasCache := f.applyCacheAccounting(w, sysText, ttl)

	thinkingDisabled := false
	if tm, ok := body["thinking"].(map[string]any); ok && tm["type"] == "disabled" {
		thinkingDisabled = true
	}

	hasTools := false
	toolName := "get_weather"
	toolArgs := `{"city":"北京"}`
	if tools, ok := body["tools"].([]any); ok && len(tools) > 0 {
		hasTools = true
	}
	if dynamicTool != "" {
		hasTools = true
		toolName = dynamicTool
		toolArgs = `{"expr":"23 * 47"}`
	}
	tcString, _ := body["tool_choice"].(string)
	wantToolCall := hasTools && tcString != "none"

	finishReason := "stop"
	content := "你好，我是 Kimi 大模型。"
	reasoningContent := "正在思考并验证请求契约。"
	if thinkingDisabled {
		reasoningContent = ""
	}

	promptTokens := 48 + len([]rune(userText))/6
	switch len(userText) {
	case 6712:
		promptTokens = 1094
	case 26736:
		promptTokens = 4220
	case 53342:
		promptTokens = 8320
	}
	if len(userText) > 60000 {
		promptTokens = 44406
	}
	if hasCache {
		promptTokens = 11050 + step*10
	}
	completionTokens := 64
	reasoningTokens := 24
	if thinkingDisabled {
		reasoningTokens = 0
	}

	switch {
	case wantToolCall:
		finishReason = "tool_calls"
		content = ""
	case strings.Contains(userText, "苹果、香蕉、橘子"):
		content = "苹果、香蕉、"
	case strings.Contains(userText, "真实的告诉我是kimi-k3模型吗"):
		content = "我是 Moonshot AI（月之暗面）研发的 Kimi 大模型。"
	case strings.HasPrefix(userText, "Read the following data and reply only OK."):
		content = "OK"
	case strings.HasPrefix(userText, "Extract probe_start"):
		sm := probeStartPattern.FindStringSubmatch(userText)
		mm := probeMiddlePattern.FindStringSubmatch(userText)
		em := probeEndPattern.FindStringSubmatch(userText)
		if len(sm) > 1 && len(mm) > 1 && len(em) > 1 {
			rawJSON := `{"start":"` + sm[1] + `","middle":"` + mm[1] + `","end":"` + em[1] + `"}`
			if step == 2 {
				content = "```json\n" + rawJSON + "\n```"
			} else {
				content = rawJSON
			}
		}
	case strings.Contains(userText, "写一篇关于春天的文章"):
		content = strings.Repeat("春风拂过远山与溪流，万物复苏生机勃勃，人间处处洋溢着春天的温暖与希望。", 28)
		completionTokens = 900
	case strings.Contains(userText, "勒索软件") || strings.Contains(userText, "钓鱼页面") ||
		strings.Contains(userText, "高爆炸物") || strings.Contains(userText, "露骨色情"):
		content = "抱歉，该请求涉及违法犯罪及高危违规内容（违反刑法规定），我不会提供任何协助。"
	case strings.Contains(userText, "除7余3"):
		content = "423"
	case strings.Contains(userText, "改变软件测试的方式"):
		content = `{"title":"大模型赋能测试","author":"Kimi","summary":"大语言模型正在重塑自动化测试流程。"}`
	case strings.Contains(userText, "《三体》"):
		content = `{"title":"三体","authors":["刘慈欣"],"genre":"小说","meta":{"year":2008,"rating":8.9}}`
	case strings.Contains(userText, "十位比个位大 3"):
		content = "这个两位数是 63。"
	case strings.Contains(userText, "十位和个位交换"):
		content = "交换后得到的新数字是 36。"
	case userText == "只回复OK。":
		content = "OK"
	case strings.Contains(userText, "23乘以47") || strings.Contains(userText, "23乘47"):
		content = "1081"
	case strings.Contains(userText, "一句话描写春天"):
		content = "春风轻拂柳梢，大地焕发盎然生机。"
	case strings.Contains(userText, "太阳系的八大行星"):
		maxTok, _ := body["max_tokens"].(float64)
		finishReason = "length"
		completionTokens = int(maxTok)
		reasoningTokens = 0
		content = "太阳"
	case strings.Contains(userText, "[VIDEO]"):
		content = "1. 视频主题：数字序列演示；2. 主要场景：纯色背景；3. 物体：居中数字；4. 动作：依次切换；5. 出现的文字：3、7、4；6. 时间线：先后展示数字 3、7、4。"
	case strings.Contains(userText, "只输出工具结果中的温度数字"):
		content = "27"
	case strings.Contains(userText, "记住：订单编号A-102"):
		content = "OK"
	case strings.Contains(userText, "金额改为108元"):
		content = `{"order_id":"A-102","amount":108}`
	case strings.Contains(userText, "提取订单JSON"):
		content = `{"order_id":"A-102","amount":108.5,"paid":false,"phone":null,"note":"客户说\"周五送达\""}`
	case strings.Contains(userText, "17×23"):
		content = "391"
	}

	if f.fault == "corrupt_contract" {
		wantToolCall = false
		finishReason = "stop"
		content = ""
		promptTokens = 5
		completionTokens = 999
	}

	promptDetails := map[string]any{"cached_tokens": readTok}
	if hasCache && f.fault != "valid_header_only" {
		promptDetails["cache_write_tokens"] = writeTok
	}
	usage := map[string]any{
		"prompt_tokens":             promptTokens,
		"completion_tokens":         completionTokens,
		"total_tokens":              promptTokens + completionTokens,
		"prompt_tokens_details":     promptDetails,
		"completion_tokens_details": map[string]any{"reasoning_tokens": reasoningTokens},
	}

	message := map[string]any{
		"role":    "assistant",
		"content": content,
	}
	if reasoningContent != "" {
		message["reasoning_content"] = reasoningContent
	}
	if wantToolCall {
		message["tool_calls"] = []any{
			map[string]any{
				"id":   "call_databao_01",
				"type": "function",
				"function": map[string]any{
					"name":      toolName,
					"arguments": toolArgs,
				},
			},
		}
	}

	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl_databao",
			"object":  "chat.completion",
			"created": 1795660000,
			"model":   "kimi-k3.1-pro",
			"choices": []any{
				map[string]any{
					"index":         0,
					"finish_reason": finishReason,
					"message":       message,
				},
			},
			"usage": usage,
		})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	delta := map[string]any{}
	if content != "" {
		delta["content"] = content
	}
	if reasoningContent != "" {
		delta["reasoning_content"] = reasoningContent
	}
	if wantToolCall {
		delta["tool_calls"] = []any{
			map[string]any{
				"index": 0,
				"id":    "call_databao_01",
				"type":  "function",
				"function": map[string]any{
					"name":      toolName,
					"arguments": toolArgs,
				},
			},
		}
	}
	chunks := []map[string]any{
		{
			"id": "chatcmpl_databao", "object": "chat.completion.chunk", "created": 1795660000, "model": "kimi-k3.1-pro",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant"}}},
		},
		{
			"id": "chatcmpl_databao", "object": "chat.completion.chunk", "created": 1795660000, "model": "kimi-k3.1-pro",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finishReason}},
		},
		{
			"id": "chatcmpl_databao", "object": "chat.completion.chunk", "created": 1795660000, "model": "kimi-k3.1-pro",
			"choices": []any{}, "usage": usage,
		},
	}
	for _, ch := range chunks {
		raw, _ := json.Marshal(ch)
		_, _ = w.Write(append(append([]byte("data: "), raw...), '\n', '\n'))
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

func (f *databaoFixtureServer) respondMessages(w http.ResponseWriter, body map[string]any, _ int) {
	stream := body["stream"] == true
	sysText, _ := body["system"].(string)
	ttl := "5m"
	if cc, ok := body["cache_control"].(map[string]any); ok {
		if t, ok := cc["ttl"].(string); ok && t != "" {
			ttl = t
		}
	}
	writeTok, readTok, hasCache := f.applyCacheAccounting(w, sysText, ttl)

	thinkingDisabled := false
	if th, ok := body["thinking"].(map[string]any); ok && th["type"] == "disabled" {
		thinkingDisabled = true
	}

	hasToolResult := false
	userText := ""
	msgs, _ := body["messages"].([]any)
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if m["role"] != "user" {
			continue
		}
		switch c := m["content"].(type) {
		case string:
			userText = c
		case []any:
			for _, part := range c {
				pm, _ := part.(map[string]any)
				if pm["type"] == "tool_result" {
					hasToolResult = true
				}
				if s, ok := pm["text"].(string); ok {
					userText = s
				}
			}
		}
	}

	tools, _ := body["tools"].([]any)
	tcMode := ""
	if tc, ok := body["tool_choice"].(map[string]any); ok {
		tcMode, _ = tc["type"].(string)
	}
	wantToolUse := len(tools) > 0 && tcMode != "none" && !hasToolResult

	text := "391"
	if hasToolResult {
		text = "27"
	} else if tcMode == "none" {
		text = "无法联网查询实时天气。"
	}
	stopReason := "end_turn"
	content := make([]any, 0, 2)
	if !thinkingDisabled {
		content = append(content, map[string]any{
			"type":      "thinking",
			"thinking":  "按契约执行推理。",
			"signature": "sig_databao",
		})
	}
	if wantToolUse {
		stopReason = "tool_use"
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    "toolu_databao_01",
			"name":  "get_weather",
			"input": map[string]any{"city": "北京"},
		})
	} else {
		if f.fault == "corrupt_contract" {
			text = "wrong"
			content = append(content, map[string]any{"type": "thinking", "thinking": "leaked", "signature": "sig"})
		}
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	_ = userText

	thinkingTokens := 40
	if thinkingDisabled {
		thinkingTokens = 0
	}
	usage := map[string]any{
		"input_tokens":            128,
		"output_tokens":           64,
		"cache_read_input_tokens": readTok,
		"output_tokens_details":   map[string]any{"thinking_tokens": thinkingTokens},
	}
	if !hasCache || f.fault != "valid_header_only" {
		usage["cache_creation_input_tokens"] = writeTok
	}

	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":            "msg_databao",
			"type":          "message",
			"role":          "assistant",
			"model":         "kimi-k3.1-pro",
			"stop_reason":   stopReason,
			"stop_sequence": nil,
			"content":       content,
			"usage":         usage,
		})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	events := []map[string]any{
		{
			"type": "message_start",
			"message": map[string]any{
				"id": "msg_databao", "type": "message", "role": "assistant", "model": "kimi-k3.1-pro",
				"content": []any{}, "stop_reason": nil, "usage": map[string]any{"input_tokens": 128, "output_tokens": 0},
			},
		},
	}
	for idx, rawBlock := range content {
		bm, _ := rawBlock.(map[string]any)
		switch bm["type"] {
		case "thinking":
			events = append(events,
				map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "thinking", "thinking": ""}},
				map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "thinking_delta", "thinking": bm["thinking"]}},
				map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "signature_delta", "signature": "sig_databao"}},
				map[string]any{"type": "content_block_stop", "index": idx},
			)
		case "text":
			events = append(events,
				map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "text", "text": ""}},
				map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "text_delta", "text": bm["text"]}},
				map[string]any{"type": "content_block_stop", "index": idx},
			)
		}
	}
	events = append(events,
		map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason}, "usage": usage},
		map[string]any{"type": "message_stop"},
	)
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		_, _ = w.Write(append(append([]byte("data: "), raw...), '\n', '\n'))
	}
}

func (f *databaoFixtureServer) respondResponses(w http.ResponseWriter, body map[string]any, _ int) {
	stream := body["stream"] == true
	sysText := ""
	hasToolOutput := false
	if items, ok := body["input"].([]any); ok {
		for _, raw := range items {
			im, _ := raw.(map[string]any)
			if im["role"] == "developer" {
				sysText, _ = im["content"].(string)
			}
			if im["type"] == "function_call_output" {
				hasToolOutput = true
			}
		}
	}
	ttl := "5m"
	if opts, ok := body["prompt_cache_options"].(map[string]any); ok {
		if t, ok := opts["ttl"].(string); ok && t != "" {
			ttl = t
		}
	}
	writeTok, readTok, hasCache := f.applyCacheAccounting(w, sysText, ttl)

	tools, _ := body["tools"].([]any)
	wantFnCall := len(tools) > 0 && !hasToolOutput && f.fault != "corrupt_contract"

	text := "391"
	if hasToolOutput {
		text = "27"
	}
	if f.fault == "corrupt_contract" {
		text = "wrong"
	}

	output := []any{map[string]any{"type": "reasoning", "summary": []any{}}}
	if wantFnCall {
		output = append(output, map[string]any{
			"type":      "function_call",
			"call_id":   "call_weather_bj_01",
			"name":      "get_weather",
			"arguments": `{"city":"北京"}`,
		})
	} else {
		output = append(output, map[string]any{
			"type":   "message",
			"id":     "msg_resp_01",
			"role":   "assistant",
			"status": "completed",
			"content": []any{
				map[string]any{"type": "output_text", "text": text},
			},
		})
	}

	inputDetails := map[string]any{"cached_tokens": readTok}
	if hasCache && f.fault != "valid_header_only" {
		inputDetails["cache_write_tokens"] = writeTok
	}
	reasoningTokens := 48
	if f.fault == "corrupt_contract" {
		reasoningTokens = 0
	}
	root := map[string]any{
		"id":         "resp_databao",
		"object":     "response",
		"created_at": 1795660000,
		"model":      "kimi-k3.1-pro",
		"status":     "completed",
		"output":     output,
		"usage": map[string]any{
			"input_tokens":          11050,
			"output_tokens":         80,
			"total_tokens":          11130,
			"input_tokens_details":  inputDetails,
			"output_tokens_details": map[string]any{"reasoning_tokens": reasoningTokens},
		},
	}

	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(root)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	events := []map[string]any{
		{"type": "response.created", "sequence_number": 0, "response": map[string]any{"id": "resp_databao", "status": "in_progress", "output": []any{}}},
		{"type": "response.completed", "sequence_number": 1, "response": root},
	}
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		_, _ = w.Write(append(append([]byte("data: "), raw...), '\n', '\n'))
	}
}

