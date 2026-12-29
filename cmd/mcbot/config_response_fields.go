package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxResponseBytes = 16 << 10

// 用规范化的十进制文本保存整数，避免经 float64 取整后改变标识或槽位。
type responseValue struct {
	kind string
	text string
}

func (v responseValue) numeric() bool { return v.kind == "integer" || v.kind == "number" }

func (v responseValue) as(kind string, convert bool) (string, bool) {
	if v.kind == "" {
		return "", false
	}
	if v.kind == kind || kind == "number" && v.numeric() || convert && kind == "string" {
		return v.text, true
	}
	if !convert || v.kind != "string" {
		return "", false
	}
	if kind == "boolean" {
		return v.text, v.text == "true" || v.text == "false"
	}
	n, problem := configNumber(v.text, "")
	if problem != nil {
		return "", false
	}
	return scalarValue(n).as(kind, false)
}

func scalarValue(raw any) responseValue {
	switch v := raw.(type) {
	case string:
		if validVariable(v) && utf8.RuneCountInString(v) <= 256 {
			return responseValue{"string", v}
		}
	case bool:
		return responseValue{"boolean", strconv.FormatBool(v)}
	case json.Number:
		if len(v) > 128 {
			return responseValue{}
		}
		if i, err := v.Int64(); err == nil {
			return responseValue{"integer", strconv.FormatInt(i, 10)}
		}
		if strings.ContainsAny(string(v), ".eE") {
			if f, err := v.Float64(); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
				return responseValue{"number", v.String()}
			}
		}
	}
	return responseValue{}
}

func literalValue(raw json.RawMessage) (responseValue, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var x any
	if d.Decode(&x) != nil {
		return responseValue{}, false
	}
	v := scalarValue(x)
	return v, v.kind != ""
}

func (v responseValue) equals(other responseValue) bool {
	if v == other {
		return true
	}
	if v.kind != "number" || other.kind != "number" {
		return false
	}
	// 避免相邻的十进制字段因浮点舍入而误匹配。
	a, okA := new(big.Rat).SetString(v.text)
	b, okB := new(big.Rat).SetString(other.text)
	return okA && okB && a.Cmp(b) == 0
}

type responseEvent struct {
	token   string
	payload map[string]any
	fields  map[string]responseValue
}

// 只接受单份有界 UTF-8 JSON，对端发送的同名键、尾随文档和过深嵌套均不能覆盖已验证的字段。
func payloadEvent(raw []byte) (responseEvent, bool) {
	if len(raw) > maxResponseBytes || !utf8.Valid(raw) || !json.Valid(raw) {
		return responseEvent{}, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	doc, err := make(configKeyPositions).jsonDocument(d, 0)
	if err != nil {
		return responseEvent{}, false
	}
	fields, ok := doc.(map[string]any)
	if !ok {
		return responseEvent{}, false
	}
	token, ok := fields["requestId"].(string)
	if !ok || token == "" {
		return responseEvent{}, false
	}
	return responseEvent{token: token, payload: fields}, true
}

func (e responseEvent) field(f responseField) (responseValue, bool) {
	if e.fields != nil {
		value, exists := e.fields[f.key]
		return value, exists
	}
	object := e.payload
	if f.list != "" {
		raw, exists := object[f.list]
		if !exists {
			return responseValue{}, false
		}
		list, ok := raw.([]any)
		if !ok {
			return responseValue{}, true
		}
		if f.index >= len(list) {
			return responseValue{}, false
		}
		object, ok = list[f.index].(map[string]any)
		if !ok {
			return responseValue{}, true
		}
	}
	raw, exists := object[f.key]
	return scalarValue(raw), exists
}

type responseResult struct {
	values fileVariables
	code   string
	field  string
}

// 匹配失败继续等待；一旦命中，所有捕获必须整批成功，不能把半份结果交给动作。
func (p *responsePlan) selectEvent(event responseEvent) (responseResult, bool) {
	for _, m := range p.Match {
		v, exists := event.field(m.selector)
		if !exists || !v.equals(m.expected) {
			return responseResult{}, false
		}
	}
	result := responseResult{values: make(fileVariables, len(p.Capture))}
	for i, c := range p.Capture {
		v, exists := event.field(c.selector)
		if !exists {
			if len(c.Default) == 0 {
				return responseResult{code: "RESPONSE_MISSING", field: fmt.Sprintf(".capture[%d].field", i)}, true
			}
			result.values[c.Name] = c.fallback
			continue
		}
		value, ok := v.as(c.Type, c.Convert)
		if !ok {
			return responseResult{code: "RESPONSE_TYPE", field: fmt.Sprintf(".capture[%d].type", i)}, true
		}
		result.values[c.Name] = value
	}
	return result, true
}
