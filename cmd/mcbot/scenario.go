package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

var scenarioIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
var scenarioOpPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

type scenarioArea struct {
	Type      string  `json:"type"`
	Center    point   `json:"center"`
	Radius    float64 `json:"radius"`
	Waypoints []point `json:"waypoints"`
}

func (a scenarioArea) valid() bool {
	switch a.Type {
	case "radius":
		return a.Center.finite() && validScenarioRadius(a.Radius)
	case "waypoints":
		if len(a.Waypoints) == 0 {
			return false
		}
		for _, p := range a.Waypoints {
			if !p.finite() {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (p point) finite() bool {
	return !math.IsNaN(p.X) && !math.IsInf(p.X, 0) &&
		!math.IsNaN(p.Y) && !math.IsInf(p.Y, 0) &&
		!math.IsNaN(p.Z) && !math.IsInf(p.Z, 0)
}

func validScenarioRadius(radius float64) bool {
	return !math.IsNaN(radius) && !math.IsInf(radius, 0) && radius >= 0.5 && radius <= 256
}

type entitySelector struct {
	Kind      string   `json:"kind"`
	Types     []string `json:"types"`
	NameRegex string   `json:"nameRegex"`
	Radius    *float64 `json:"radius"`
	Priority  string   `json:"priority"`
	re        *regexp.Regexp
}

type attackStop struct {
	DurationMS               int64   `json:"durationMs"`
	DamageAtLeast            float64 `json:"damageAtLeast"`
	KillsAtLeast             int     `json:"killsAtLeast"`
	ProbeEvent               string  `json:"probeEvent"`
	EvidenceWindowMS         int64   `json:"evidenceWindowMs"`
	MinDamageEventsPerWindow int     `json:"minDamageEventsPerWindow"`
	MinClientAttackAttempts  int     `json:"minClientAttackAttempts"`
	SuccessPolicy            string  `json:"successPolicy"`
}

type scenarioPauseRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

type scenarioRespawnSpec struct {
	MaxAttempts    int   `json:"maxAttempts"`
	RetryBackoffMS int64 `json:"retryBackoffMs"`
	TimeoutMS      int64 `json:"timeoutMs"`
}

type scenarioStep struct {
	ID                      string               `json:"id"`
	Type                    string               `json:"type"`
	TimeoutMS               int64                `json:"timeoutMs"`
	DurationMS              int64                `json:"durationMs"`
	MaxAttempts             int                  `json:"maxAttempts"`
	RetryBackoffMS          int64                `json:"retryBackoffMs"`
	ResumePolicy            string               `json:"resumePolicy"`
	Command                 string               `json:"command"`
	Event                   string               `json:"event"`
	Key                     string               `json:"key"`
	Release                 json.RawMessage      `json:"release"`
	TimeoutPolicy           string               `json:"timeoutPolicy"`
	Area                    scenarioArea         `json:"area"`
	MaxPathFailures         int                  `json:"maxPathFailures"`
	Pos                     *point               `json:"pos"`
	Radius                  float64              `json:"radius"`
	AreaID                  string               `json:"areaId"`
	RequireProbeEvent       string               `json:"requireProbeEvent"`
	Selector                entitySelector       `json:"selector"`
	Stop                    attackStop           `json:"stop"`
	AttackIntervalMS        int64                `json:"attackIntervalMs"`
	Chase                   bool                 `json:"chase"`
	Reacquire               *bool                `json:"reacquire"`
	TargetNotFoundTimeoutMS *int64               `json:"targetNotFoundTimeoutMs"`
	LegacyDurationSuccess   bool                 `json:"legacyDurationSuccess"`
	EntryStepID             string               `json:"entryStepId"`
	Behavior                string               `json:"behavior"`
	Target                  string               `json:"target"`
	Step                    *operation           `json:"step"`
	SearchArea              *scenarioArea        `json:"searchArea"`
	PauseMS                 scenarioPauseRange   `json:"pauseMs"`
	Respawn                 *scenarioRespawnSpec `json:"respawn"`
	Op                      string               `json:"op"`
	Args                    json.RawMessage      `json:"args"`
	legacy                  behaviorPlan
}

type scenarioPlan struct {
	Key               string         `json:"key"`
	Percent           float64        `json:"percent"`
	Steps             []scenarioStep `json:"steps"`
	Seed              int64          `json:"seed"`
	BotOrdinal        int64          `json:"botOrdinal"`
	RunDeadlineUnixMS int64          `json:"runDeadlineUnixMs"`
	StageIndex        int            `json:"stageIndex"`
	RoomKey           string         `json:"roomKey"`
	index             map[string]int
}

func parseScenario(c jmBotConfig) (*scenarioPlan, error) {
	raw := c.Scenario
	if len(raw) == 0 || string(raw) == "null" {
		if c.ResumeStepID != "" {
			return nil, fmt.Errorf("恢复步骤需要场景")
		}
		return nil, nil
	}
	if raw[0] == '"' {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return nil, err
		}
		raw = []byte(str)
	}
	var env struct {
		Scenario                            *scenarioPlan
		Seed, BotOrdinal, RunDeadlineUnixMS *int64
		StageIndex                          int
		RoomKey                             string
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("场景格式无效: %w", err)
	}
	p := env.Scenario
	if p == nil {
		p = &scenarioPlan{}
		if err := json.Unmarshal(raw, p); err != nil {
			return nil, err
		}
	} else {
		if env.Seed != nil {
			p.Seed = *env.Seed
		}
		if env.BotOrdinal != nil {
			p.BotOrdinal = *env.BotOrdinal
		}
		if env.RunDeadlineUnixMS != nil {
			p.RunDeadlineUnixMS = *env.RunDeadlineUnixMS
		}
		p.StageIndex, p.RoomKey = env.StageIndex, env.RoomKey
	}
	if !scenarioIDPattern.MatchString(p.Key) || len(p.Steps) == 0 || len(p.Steps) > 100 {
		return nil, fmt.Errorf("缺少场景键或步骤数超出范围")
	}
	if c.CohortKey != "" && c.CohortKey != p.Key {
		return nil, fmt.Errorf("场景分组不匹配")
	}
	if p.Percent == 0 {
		p.Percent = 100
	}
	if p.Percent < 1 || p.Percent > 100 {
		return nil, fmt.Errorf("场景比例无效")
	}
	p.index = map[string]int{}
	for n := range p.Steps {
		s := &p.Steps[n]
		if _, dup := p.index[s.ID]; dup || !scenarioIDPattern.MatchString(s.ID) {
			return nil, fmt.Errorf("步骤标识缺失或重复: %q", s.ID)
		}
		p.index[s.ID] = n
		if err := s.prepare(); err != nil {
			return nil, fmt.Errorf("步骤 %s: %w", s.ID, err)
		}
	}
	if err := p.validateRespawnReferences(); err != nil {
		return nil, err
	}
	if c.ResumeStepID != "" {
		if _, ok := p.index[c.ResumeStepID]; !ok {
			return nil, fmt.Errorf("恢复步骤 %q 不存在", c.ResumeStepID)
		}
	}
	return p, nil
}

func (s *scenarioStep) prepare() error {
	if s.MaxAttempts == 0 {
		s.MaxAttempts = 1
	}
	if s.TimeoutMS == 0 {
		s.TimeoutMS = defaultScenarioTimeout(s.Type)
	}
	if s.TimeoutMS < 100 || s.TimeoutMS > 3600000 || s.MaxAttempts < 1 || s.MaxAttempts > 10 || s.RetryBackoffMS < 0 || s.RetryBackoffMS > 60000 {
		return fmt.Errorf("步骤时长或重试范围无效")
	}
	if s.ResumePolicy == "" {
		s.ResumePolicy = "restart_step"
	}
	switch s.ResumePolicy {
	case "fail", "restart_step", "restart_scenario":
	default:
		return fmt.Errorf("恢复策略无效")
	}
	switch s.Type {
	case "wait_spawn":
	case "wait":
		if s.DurationMS < 1 {
			return fmt.Errorf("等待时间无效")
		}
	case "send_command":
		length := utf8.RuneCountInString(s.Command)
		if length < 1 || length > 256 || strings.ContainsAny(s.Command, "\r\n\x00") {
			return fmt.Errorf("缺少命令")
		}
	case "wait_probe_event":
		if strings.TrimSpace(s.Event) == "" {
			return fmt.Errorf("缺少探针事件类型")
		}
	case "barrier":
		var release struct {
			Type  string `json:"type"`
			Value *int   `json:"value"`
		}
		if !scenarioIDPattern.MatchString(s.Key) || json.Unmarshal(s.Release, &release) != nil {
			return fmt.Errorf("屏障配置无效")
		}
		switch release.Type {
		case "all":
			if release.Value != nil && *release.Value != 0 {
				return fmt.Errorf("屏障配置无效")
			}
		case "count":
			if release.Value == nil || *release.Value < 1 {
				return fmt.Errorf("屏障配置无效")
			}
		case "percent":
			if release.Value == nil || *release.Value < 1 || *release.Value > 100 {
				return fmt.Errorf("屏障配置无效")
			}
		default:
			return fmt.Errorf("屏障配置无效")
		}
		if s.TimeoutPolicy == "" {
			s.TimeoutPolicy = "fail"
		}
		if s.TimeoutPolicy != "fail" && s.TimeoutPolicy != "release-arrived" {
			return fmt.Errorf("屏障超时策略无效")
		}
	case "roam_in_area":
		if s.MaxPathFailures == 0 {
			s.MaxPathFailures = 3
		}
		if !s.Area.valid() || s.DurationMS <= 0 || s.PauseMS.Min < 0 || s.PauseMS.Max < s.PauseMS.Min || s.MaxPathFailures < 1 || s.MaxPathFailures > 100 {
			return fmt.Errorf("漫游范围或时间无效")
		}
	case "move_to_and_wait":
		if s.Pos == nil || !s.Pos.finite() || !validScenarioRadius(s.Radius) ||
			s.RequireProbeEvent != "" && (s.RequireProbeEvent != "area_arrived" || strings.TrimSpace(s.AreaID) == "") {
			return fmt.Errorf("移动目标或到达事件无效")
		}
	case "find_entity", "attack_until":
		sel := &s.Selector
		if sel.Radius == nil || !validScenarioRadius(*sel.Radius) || len(sel.Types) > 32 || utf8.RuneCountInString(sel.NameRegex) > 128 {
			return fmt.Errorf("实体选择器无效")
		}
		switch sel.Priority {
		case "", "nearest", "lowest_health", "random":
		default:
			return fmt.Errorf("选择优先级无效")
		}
		if sel.NameRegex != "" {
			re, err := regexp.Compile(sel.NameRegex)
			if err != nil {
				return err
			}
			sel.re = re
		}
		if s.Type == "attack_until" {
			q := &s.Stop
			if s.Respawn != nil {
				if s.Respawn.MaxAttempts < 1 || s.Respawn.MaxAttempts > 1000 ||
					s.Respawn.TimeoutMS < 1 || s.Respawn.TimeoutMS > 300000 ||
					s.Respawn.RetryBackoffMS < 0 || s.Respawn.RetryBackoffMS > 300000 {
					return fmt.Errorf("重生参数无效")
				}
			}
			if q.DurationMS <= 0 ||
				s.AttackIntervalMS < 100 || s.AttackIntervalMS > 5000 ||
				s.TargetNotFoundTimeoutMS != nil && (*s.TargetNotFoundTimeoutMS < 0 || *s.TargetNotFoundTimeoutMS > 86400000) ||
				q.MinClientAttackAttempts < 0 || q.KillsAtLeast < 0 || q.DamageAtLeast < 0 ||
				q.DamageAtLeast != q.DamageAtLeast || math.IsInf(q.DamageAtLeast, 0) ||
				s.MaxPathFailures < 0 || s.MaxPathFailures > 100 {
				return fmt.Errorf("攻击条件无效")
			}
			if q.SuccessPolicy == "" {
				q.SuccessPolicy = "any"
			}
			if q.SuccessPolicy != "any" && q.SuccessPolicy != "all" {
				return fmt.Errorf("攻击成功策略无效")
			}
			if q.EvidenceWindowMS != 0 || q.MinDamageEventsPerWindow != 0 {
				if q.EvidenceWindowMS < 1000 || q.EvidenceWindowMS > 300000 ||
					q.MinDamageEventsPerWindow < 1 || q.MinDamageEventsPerWindow > 100000 ||
					q.DurationMS < q.EvidenceWindowMS {
					return fmt.Errorf("攻击证据窗口无效")
				}
			}
			trusted := q.DamageAtLeast > 0 || q.KillsAtLeast > 0 || strings.TrimSpace(q.ProbeEvent) != "" ||
				q.MinDamageEventsPerWindow > 0 || q.MinClientAttackAttempts > 0
			if !trusted && !s.LegacyDurationSuccess {
				return fmt.Errorf("攻击停止条件缺少可信断言")
			}
			if s.SearchArea != nil && !s.SearchArea.valid() {
				return fmt.Errorf("搜索区域无效")
			}
		}
	case "respawn_and_rejoin":
		if !scenarioIDPattern.MatchString(s.EntryStepID) {
			return fmt.Errorf("重生入口步骤标识无效")
		}
	case "bot_op":
		if !scenarioOpPattern.MatchString(s.Op) {
			return fmt.Errorf("原版操作名无效")
		}
		if len(s.Args) > 65536 {
			return fmt.Errorf("原版操作参数过大")
		}
		if len(s.Args) > 0 {
			var object map[string]any
			if err := json.Unmarshal(s.Args, &object); err != nil {
				return fmt.Errorf("原版操作参数必须是 JSON 对象")
			}
		}
	case "legacy_behavior":
		var raw json.RawMessage
		if s.Step != nil {
			raw, _ = json.Marshal(behaviorConfig{Steps: []operation{*s.Step}})
		}
		var err error
		s.legacy, err = parseBehavior(s.Behavior, s.Target, raw)
		if err != nil {
			return err
		}
		if s.DurationMS <= 0 {
			return fmt.Errorf("兼容行为缺少时长")
		}
	default:
		return fmt.Errorf("未知动作 %q", s.Type)
	}
	return nil
}

func defaultScenarioTimeout(actionType string) int64 {
	switch actionType {
	case "send_command":
		return 10000
	case "barrier", "respawn_and_rejoin":
		return 60000
	case "move_to_and_wait":
		return 45000
	case "attack_until", "roam_in_area", "wait", "legacy_behavior":
		return 3600000
	default:
		return 30000
	}
}

func (p *scenarioPlan) validateRespawnReferences() error {
	for _, step := range p.Steps {
		if step.Type != "respawn_and_rejoin" {
			continue
		}
		if _, ok := p.index[step.EntryStepID]; !ok {
			return fmt.Errorf("步骤 %s: 引用的入口步骤不存在", step.ID)
		}
	}
	state := make(map[string]uint8, len(p.Steps))
	var visit func(string) error
	visit = func(id string) error {
		if state[id] == 2 {
			return nil
		}
		if state[id] == 1 {
			return fmt.Errorf("respawn 引用形成无界递归")
		}
		state[id] = 1
		step := p.Steps[p.index[id]]
		if step.Type == "respawn_and_rejoin" {
			if err := visit(step.EntryStepID); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for _, step := range p.Steps {
		if err := visit(step.ID); err != nil {
			return fmt.Errorf("步骤 %s: %w", step.ID, err)
		}
	}
	return nil
}

type actionEvent struct {
	BotID            string `json:"botId"`
	SessionID        string `json:"sessionId"`
	Generation       int64  `json:"generation"`
	ActionRunID      string `json:"actionRunId"`
	StepID           string `json:"stepId"`
	Attempt          int64  `json:"attempt"`
	Status           string `json:"status"`
	ErrorCode        string `json:"errorCode,omitempty"`
	Message          string `json:"message,omitempty"`
	CorrelationToken string `json:"correlationToken,omitempty"`
	Result           any    `json:"result,omitempty"`
	DurationMS       int64  `json:"durationMs"`
	ObservedAt       int64  `json:"observedAt"`
}

type actionSignal struct {
	SignalID         string          `json:"signalId"`
	BotID            string          `json:"botId"`
	SessionID        string          `json:"sessionId"`
	Generation       int64           `json:"generation"`
	ActionRunID      string          `json:"actionRunId"`
	StepID           string          `json:"stepId"`
	Type             string          `json:"type"`
	CorrelationToken string          `json:"correlationToken"`
	Payload          json.RawMessage `json:"payload"`
	ObservedAt       int64           `json:"observedAt"`
	payload          map[string]any
}

type signalReceipt struct {
	SignalID  string `json:"signalId"`
	Accepted  bool   `json:"accepted"`
	Skipped   bool   `json:"skipped"`
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode,omitempty"`
	Error     string `json:"error,omitempty"`
}

func newRunID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = (id[6] & 15) | 64
	id[8] = (id[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func (s *actionSignal) decode() {
	if s.payload != nil {
		return
	}
	s.payload = map[string]any{}
	if len(s.Payload) == 0 || string(s.Payload) == "null" {
		return
	}
	var m map[string]any
	if json.Unmarshal(s.Payload, &m) == nil && m != nil {
		s.payload = m
	}
}

func (s *actionSignal) payloadNumber(keys ...string) (float64, bool) {
	s.decode()
	for _, key := range keys {
		if raw, ok := s.payload[key]; ok {
			if v, ok := raw.(float64); ok {
				return v, true
			}
		}
	}
	return 0, false
}

func (s *actionSignal) payloadString(key string) (string, bool) {
	s.decode()
	v, ok := s.payload[key].(string)
	return v, ok
}

func (s *actionSignal) eventType() string {
	if s.Type != "probe" {
		return s.Type
	}
	if v, ok := s.payloadString("eventType"); ok {
		return v
	}
	return ""
}

func (s *actionSignal) eventTime(field string) (int64, bool) {
	if v, ok := s.payloadNumber(field); ok {
		return int64(v), true
	}
	if s.ObservedAt != 0 {
		return s.ObservedAt, true
	}
	return 0, false
}

var templateVar = regexp.MustCompile(`{{\s*([A-Za-z][A-Za-z0-9]*)\s*}}`)

var scenarioTemplateVars = map[string]bool{
	"botName": true, "botUuid": true, "runId": true,
	"cohortKey": true, "correlationToken": true, "roomKey": true,
}

func expandScenarioTemplate(template string, vars map[string]string) (string, error) {
	var firstErr error
	out := templateVar.ReplaceAllStringFunc(template, func(match string) string {
		parts := templateVar.FindStringSubmatch(match)
		if len(parts) != 2 || !scenarioTemplateVars[parts[1]] {
			if firstErr == nil {
				firstErr = fmt.Errorf("未知模板变量 %s", parts[1])
			}
			return ""
		}
		value := vars[parts[1]]
		if value == "" {
			if firstErr == nil {
				firstErr = fmt.Errorf("模板变量 %s 缺少值", parts[1])
			}
			return ""
		}
		return value
	})
	if firstErr != nil {
		return "", firstErr
	}
	if strings.Contains(out, "{{") || strings.Contains(out, "}}") {
		return "", fmt.Errorf("模板表达式格式无效")
	}
	return out, nil
}
