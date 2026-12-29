package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wcpe/mcbot/bot"
)

// 配置仅选择公开的标量，列表只允许一个固定下标，不能沿任意对象路径取值。
type responseField struct {
	key   string
	list  string
	index int
}

type responseMatch struct {
	Field    string          `json:"field"`
	Equals   json.RawMessage `json:"equals"`
	selector responseField
	expected responseValue
}

type responseCapture struct {
	Field    string          `json:"field"`
	Name     string          `json:"name"`
	Type     string          `json:"type"`
	Convert  bool            `json:"convert"`
	Default  json.RawMessage `json:"default"`
	selector responseField
	fallback string
}

type responsePlan struct {
	Source    string `json:"source"`
	Channel   string `json:"channel"`
	Request   string `json:"request"`
	TimeoutMS int64  `json:"timeoutMs"`
	Retry     *struct {
		MaxAttempts int   `json:"maxAttempts"`
		BackoffMS   int64 `json:"backoffMs"`
		Idempotent  bool  `json:"idempotent"`
	} `json:"retry"`
	Match    []responseMatch   `json:"match"`
	Capture  []responseCapture `json:"capture"`
	template boundCommand
}

func selectResponseField(source, field string) (responseField, bool) {
	f := responseField{key: field}
	if list, rest, ok := strings.Cut(field, "["); ok {
		index, key, found := strings.Cut(rest, "].")
		n, err := strconv.Atoi(index)
		if !found || err != nil || n < 0 || n >= 64 || source != "payload" || list != "items" && list != "options" {
			return f, false
		}
		f = responseField{key: key, list: list, index: n}
	}
	switch source {
	case "message":
		return f, f.key == "text"
	case "block_change":
		return f, f.key == "x" || f.key == "y" || f.key == "z" || f.key == "state"
	case "position":
		return f, f.key == "x" || f.key == "y" || f.key == "z" || f.key == "yaw" || f.key == "pitch"
	case "payload":
		switch f.key {
		case "id", "name", "text", "value", "slot", "index", "count", "ok", "status", "result":
			return f, true
		}
	}
	return f, false
}

func (b *stepBuilder) response(raw json.RawMessage, id, at string) (scenarioStep, *configError) {
	s := scenarioStep{Type: "wait_response", MaxAttempts: 1, ResumePolicy: "restart_step"}
	var p responsePlan
	if json.Unmarshal(raw, &p) != nil {
		return s, invalidConfig(at, "响应配置无效")
	}
	s.TimeoutMS = p.TimeoutMS
	if s.TimeoutMS == 0 {
		s.TimeoutMS = 10000
	}
	if retry := p.Retry; retry != nil {
		if p.Request != "" && !retry.Idempotent {
			return s, invalidConfig(at+".retry.idempotent", "重发请求必须显式声明幂等")
		}
		s.MaxAttempts = retry.MaxAttempts
		s.RetryBackoffMS = retry.BackoffMS
		if s.RetryBackoffMS == 0 {
			s.RetryBackoffMS = 100
		}
	}
	if p.Request != "" {
		if err := b.actions.check("command", bot.ActionReadiness{}, "offline"); err != nil {
			return s, invalidConfig(at+".request", "当前协议不支持发送命令")
		}
		cmd, problem := b.requestTemplate(p.Request, p.Source == "payload" || p.Source == "message", at+".request")
		if problem != nil {
			return s, problem
		}
		p.template = cmd
	}
	for i := range p.Match {
		m := &p.Match[i]
		pos := fmt.Sprintf("%s.match[%d]", at, i)
		var ok bool
		m.selector, ok = selectResponseField(p.Source, m.Field)
		if !ok {
			return s, invalidConfig(pos+".field", "事件不支持该匹配字段")
		}
		m.expected, ok = literalValue(m.Equals)
		if !ok {
			return s, invalidConfig(pos+".equals", "需要可比较的标量")
		}
		if p.Source == "message" && m.expected.kind != "string" || p.Source == "position" && !m.expected.numeric() || p.Source == "block_change" && m.expected.kind != "integer" {
			return s, invalidConfig(pos+".equals", "条件类型与事件字段不符")
		}
	}
	for i := range p.Capture {
		c := &p.Capture[i]
		pos := fmt.Sprintf("%s.capture[%d]", at, i)
		if _, exists := b.vars[c.Name]; exists || b.declared[c.Name] || c.Name == "requestId" {
			return s, invalidConfig(pos+".name", "捕获名重复、与配置变量冲突或使用了保留名")
		}
		if len(b.declared) >= 64 {
			return s, invalidConfig(pos+".name", "每组最多声明 64 个捕获变量")
		}
		var ok bool
		c.selector, ok = selectResponseField(p.Source, c.Field)
		if !ok {
			return s, invalidConfig(pos+".field", "事件不支持该捕获字段")
		}
		if !c.Convert && (p.Source == "message" && c.Type != "string" ||
			(p.Source == "position" || p.Source == "block_change") && c.Type != "number" && c.Type != "integer") {
			return s, invalidConfig(pos+".type", "来源类型与捕获类型不符，请显式指定允许的转换")
		}
		if (p.Source == "position" || p.Source == "block_change") && c.Type == "boolean" {
			return s, invalidConfig(pos+".type", "数值事件不支持布尔转换")
		}
		if len(c.Default) > 0 {
			v, valid := literalValue(c.Default)
			c.fallback, ok = v.as(c.Type, false)
			if !valid || !ok {
				return s, invalidConfig(pos+".default", "默认值必须与目标类型一致")
			}
		}
		b.declared[c.Name] = true
		b.available[c.Name] = c.Type
	}
	if b.group.responses == nil {
		b.group.responses = make(map[string]*responsePlan)
	}
	b.group.responses[id] = &p
	return s, nil
}

type boundStep struct {
	raw       json.RawMessage
	vars      fileVariables
	actions   ipcActionSet
	variables map[string]string
}

type boundCommand struct {
	text       string
	vars       fileVariables
	inputs     []string
	correlated bool
}

func numericBinding(field, kind string) bool {
	switch field {
	case "x", "y", "z", "yaw", "pitch", "radius":
		return kind == "integer" || kind == "number"
	default:
		return kind == "integer"
	}
}

// 服务端响应永远不能改变命令名、构造额外参数或引入第二次模板求值。
var safeArgument = regexp.MustCompile(`^[\p{L}\p{N}_.:+-]{1,128}$`)

func commandArgument(cmd, token string) bool {
	space := strings.IndexByte(cmd, ' ')
	return space > 1 && strings.Index(cmd, token) > space
}

func (b *stepBuilder) requestTemplate(text string, correlated bool, at string) (boundCommand, *configError) {
	cmd := boundCommand{text: text, vars: b.vars, correlated: correlated}
	if _, exists := b.vars["requestId"]; exists && correlated {
		return cmd, invalidConfig(at, "requestId 为关联请求保留，不能使用同名配置变量")
	}
	ids := 0
	example := make(fileVariables)
	for _, token := range templateVar.FindAllStringSubmatch(text, -1) {
		key := token[1]
		if key == "requestId" {
			ids++
		} else if _, ok := b.available[key]; ok {
			cmd.inputs = append(cmd.inputs, key)
			example[key] = "1"
		} else if _, ok := b.vars[key]; ok {
			continue
		} else {
			return cmd, invalidConfig(at, "请求引用了未定义变量")
		}
		if !commandArgument(text, token[0]) {
			return cmd, invalidConfig(at, "关联标识或捕获值只能作为命令参数")
		}
	}
	if correlated && ids != 1 || !correlated && ids != 0 {
		return cmd, invalidConfig(at, "消息和插件请求必须使用一次 {{requestId}}，原生事件不支持此标识")
	}
	if _, ok := cmd.bind(example, strings.Repeat("0", 36)); !ok {
		return cmd, invalidConfig(at, "请求模板或长度无效")
	}
	return cmd, nil
}

func (c boundCommand) bind(values fileVariables, token string) (string, bool) {
	vars := maps.Clone(c.vars)
	if c.correlated {
		vars["requestId"] = token
	}
	for _, key := range c.inputs {
		v, ok := values[key]
		if !ok || !safeArgument.MatchString(v) {
			return "", false
		}
		vars[key] = v
	}
	command, problem := vars.expand(c.text, "")
	return command, problem == nil && validResponseCommand(command)
}

func validResponseCommand(command string) bool {
	if len(command) < 2 || command[0] != '/' || utf8.RuneCountInString(command) > 256 || strings.ContainsAny(command, "\x00\r\n") {
		return false
	}
	first, _ := utf8.DecodeRuneInString(command[1:])
	return !unicode.IsSpace(first)
}

func (b *boundStep) bind(values fileVariables) (scenarioStep, *configError) {
	vars := maps.Clone(b.vars)
	for key, field := range b.variables {
		value, ok := values[key]
		if !ok || field == "command" && !safeArgument.MatchString(value) {
			return scenarioStep{}, invalidConfig("$."+field, "响应参数缺失或不能安全绑定")
		}
		vars[key] = value
	}
	builder := stepBuilder{vars: vars, actions: b.actions}
	var check boundStep
	return check.prepare(&builder, b.raw, "$")
}
