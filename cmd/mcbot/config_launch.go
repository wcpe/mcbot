package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type fileGroup struct {
	Name              string          `json:"name"`
	Usernames         []string        `json:"usernames"`
	UsernameTemplate  string          `json:"usernameTemplate"`
	Count             int             `json:"count"`
	StartIndex        *int            `json:"startIndex"`
	Profile           json.RawMessage `json:"profile"`
	Vars              variableDefs    `json:"vars"`
	Seed              *int64          `json:"seed"`
	StartDelayMS      int64           `json:"startDelayMs"`
	BatchSize         int             `json:"batchSize"`
	BatchIntervalMS   int64           `json:"batchIntervalMs"`
	ReconnectAttempts int             `json:"reconnectAttempts"`
	ReconnectDelayMS  int64           `json:"reconnectDelayMs"`
}

// 公开计划只包含序号，不能把玩家名、服务器、画像或变量值带入诊断。
type launchSlot struct {
	Bot      int   `json:"bot"`
	Group    int   `json:"group"`
	Member   int   `json:"member"`
	Batch    int   `json:"batch"`
	OffsetMS int64 `json:"offsetMs"`
}

var generatedUsername = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)

func (g fileGroup) members(at string) ([]string, *configError) {
	if g.Count == 0 {
		return g.Usernames, nil
	}
	if strings.Count(g.UsernameTemplate, "{{index}}") != 1 {
		return nil, invalidConfig(at+".usernameTemplate", "身份模板需要一个 {{index}}")
	}
	start := 1
	if g.StartIndex != nil {
		start = *g.StartIndex
	}
	template := strings.ReplaceAll(g.UsernameTemplate, "{{group}}", g.Name)
	out := make([]string, g.Count)
	for i := range out {
		out[i] = strings.Replace(template, "{{index}}", strconv.Itoa(start+i), 1)
		if !generatedUsername.MatchString(out[i]) {
			return nil, invalidConfig(at+".usernameTemplate", "生成的名称必须是 1 到 16 个英文字母、数字或下划线")
		}
	}
	return out, nil
}

func (p *filePlan) addLaunches(group int, g fileGroup, n int) *configError {
	// 新增一个组不能改变其他组的成员排列。复用场景随机源，未指定种子时保持声明顺序。
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	if g.Seed != nil {
		r := newScenarioRandom(fmt.Sprintf("%s:%d", g.Name, *g.Seed))
		for i := len(order) - 1; i > 0; i-- {
			j := r.intRange(0, i)
			order[i], order[j] = order[j], order[i]
		}
	}
	base := len(p.Schedule)
	for i, member := range order {
		batch := i / max(1, g.BatchSize)
		offset := g.StartDelayMS + int64(batch)*g.BatchIntervalMS
		if offset >= p.TimeoutMS {
			field := "batchIntervalMs"
			if batch == 0 {
				field = "startDelayMs"
			}
			return invalidConfig(fmt.Sprintf("$.groups[%d].%s", group, field), "计划启动时间超出整次运行时限")
		}
		p.Schedule = append(p.Schedule, launchSlot{Bot: base + member + 1, Group: group, Member: member, Batch: batch, OffsetMS: offset})
	}
	return nil
}

func (p *filePlan) prepareLaunches() *configError {
	// 同一时刻按组声明顺序、组内抽取顺序启动，不以 goroutine 抢占顺序分配身份。
	slices.SortStableFunc(p.Schedule, func(a, b launchSlot) int { return cmp.Compare(a.OffsetMS, b.OffsetMS) })
	// 假设达到必要门槛的组能立即腾出全部名额。即使如此都无法启动的计划
	// 必然会卡住，例如两个组各需要两人、交错入场却只有两个连接名额。
	admitted := make([]int, len(p.Groups))
	held := 0
	for _, slot := range p.Schedule {
		if held >= p.MaxConcurrent {
			return invalidConfig("$.run.maxConcurrent", "启动顺序使多个组在屏障前占满名额，请增大并发或调整批次")
		}
		need := p.Groups[slot.Group].together
		if admitted[slot.Group] < need {
			admitted[slot.Group]++
			held++
			if admitted[slot.Group] == need {
				held -= need
			}
		}
	}
	return nil
}

func (b *stepBuilder) barrier(data json.RawMessage, id, pos string) (scenarioStep, *configError) {
	var input struct {
		Key       string `json:"key"`
		TimeoutMS int64  `json:"timeoutMs"`
		Release   struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"release"`
	}
	step := scenarioStep{Type: "barrier"}
	if json.Unmarshal(data, &input) != nil {
		return step, invalidConfig(pos, "屏障配置无效")
	}
	step.Key, step.TimeoutMS = input.Key, input.TimeoutMS
	release := struct {
		Type  string `json:"type"`
		Value int64  `json:"value,omitempty"`
	}{Type: input.Release.Type}
	if release.Type != "all" {
		at := pos + ".release.value"
		text, problem := b.vars.expand(strings.Trim(string(input.Release.Value), `"`), at)
		if problem != nil {
			return step, problem
		}
		n, problem := configNumber(text, at)
		if problem != nil {
			return step, problem
		}
		value, err := n.Int64()
		if err != nil || value < 1 || value > 100 {
			return step, invalidConfig(at, "屏障人数或比例无效")
		}
		release.Value = value
	}
	step.Release, _ = json.Marshal(release)
	if err := step.prepare(); err != nil {
		return step, invalidConfig(pos, "屏障配置或时限无效")
	}
	// 分母固定为该组全部计划成员，缺席和重连都不能降低门槛。
	size := len(b.group.Usernames)
	required := size
	switch release.Type {
	case "count":
		required = int(release.Value)
	case "percent":
		required = (size*int(release.Value) + 99) / 100
	}
	if required > size {
		return step, invalidConfig(pos+".release.value", "屏障人数超过该组成员数")
	}
	if required > b.maxConcurrent {
		return step, invalidConfig(pos+".release", "屏障人数超过 run.maxConcurrent")
	}
	if b.group.barriers == nil {
		b.group.barriers = make(map[string]int)
	}
	b.group.barriers[id] = required
	return step, nil
}
