package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// 分支只持有已校验的子计划。条件比较及循环次数不在运行中解释脚本。
type controlPlan struct {
	kind      string
	branches  []scenarioPlan
	limit     int
	count     int
	condition fileCondition
}

type fileCondition struct {
	Var      string          `json:"var"`
	Equals   json.RawMessage `json:"equals"`
	Spawned  *bool           `json:"spawned"`
	Dead     *bool           `json:"dead"`
	matched  bool
	dynamic  bool
	expected string
}

func (c fileCondition) evaluate(caps scenarioCapabilities) bool {
	switch {
	case c.Spawned != nil:
		return caps.isSpawned() == *c.Spawned
	case c.Dead != nil:
		return caps.isDead() == *c.Dead
	default:
		return c.matched
	}
}

type fileControl struct {
	Type      string              `json:"type"`
	TimeoutMS int64               `json:"timeoutMs"`
	Steps     []json.RawMessage   `json:"steps"`
	Branches  [][]json.RawMessage `json:"branches"`
	Limit     int                 `json:"limit"`
	Count     json.RawMessage     `json:"count"`
	When      fileCondition       `json:"when"`
	Then      []json.RawMessage   `json:"then"`
	Else      []json.RawMessage   `json:"else"`
}

type stepCost struct {
	width, work  int
	motion, goal bool
	// 成员成功完成这段步骤之前，至少需要同组多少人同时在场。
	together int
}

func actionCost(s scenarioStep) stepCost {
	cost := stepCost{width: 1, work: 1}
	switch s.Op {
	case "move_to", "move", "look_move", "look", "respawn":
		cost.motion = true
		cost.goal = s.Op == "move_to"
	}
	return cost
}

func (c *stepCost) sequence(next stepCost) {
	c.width = max(c.width, next.width)
	c.work += next.work
	c.motion = c.motion || next.motion
	c.goal = c.goal || next.goal
	c.together = max(c.together, next.together)
}

func (b *stepBuilder) control(data json.RawMessage, id, pos, source string, depth int) (scenarioStep, stepCost, *configError) {
	var input fileControl
	var cost stepCost
	step := scenarioStep{Type: "file_control", MaxAttempts: 1, ResumePolicy: "restart_step"}
	if depth >= 6 {
		return step, cost, invalidConfig(pos, "控制结构超过 6 层")
	}
	if json.Unmarshal(data, &input) != nil {
		return step, cost, invalidConfig(pos, "控制结构无效")
	}
	step.TimeoutMS = input.TimeoutMS
	if step.TimeoutMS == 0 {
		step.TimeoutMS = defaultScenarioTimeout(step.Type)
	}
	c := &controlPlan{kind: input.Type, limit: 1, count: 1, condition: input.When}
	lists := [][]json.RawMessage{input.Steps}
	keys := []string{"steps"}
	switch c.kind {
	case "repeat":
		text, problem := b.vars.expand(strings.Trim(string(input.Count), `"`), pos+".count")
		if problem != nil {
			return step, cost, problem
		}
		number, problem := configNumber(text, pos+".count")
		if problem != nil {
			return step, cost, problem
		}
		count, err := number.Int64()
		if err != nil || count < 1 || count > 32 {
			return step, cost, invalidConfig(pos+".count", "重复次数必须为 1 到 32")
		}
		c.count = int(count)
	case "if":
		if name := c.condition.Var; name != "" {
			actual, ok := b.vars[name]
			_, c.condition.dynamic = b.available[name]
			if !ok && !c.condition.dynamic {
				return step, cost, invalidConfig(pos+".when.var", "条件变量未定义")
			}
			expected := string(c.condition.Equals)
			if strings.HasPrefix(expected, `"`) {
				if json.Unmarshal(c.condition.Equals, &expected) != nil || !validVariable(expected) {
					return step, cost, invalidConfig(pos+".when.equals", "比较值必须为字面量")
				}
			}
			c.condition.matched = actual == expected
			c.condition.expected = expected
		}
		lists = [][]json.RawMessage{input.Then, input.Else}
		keys = []string{"then", "else"}
	case "parallel":
		lists = input.Branches
		c.limit = input.Limit
		if c.limit == 0 {
			c.limit = 4
		}
		c.limit = min(c.limit, len(lists))
		keys = make([]string, len(lists))
		for i := range keys {
			keys[i] = fmt.Sprintf("branches[%d]", i)
		}
	}
	widths := make([]int, 0, len(lists))
	// 同级分支只能读取进入控制步骤前的值。必定运行的步骤完成后才向后续步骤开放其输出。
	before := b.available
	after := maps.Clone(before)
	for i, list := range lists {
		b.available = maps.Clone(before)
		sub := scenarioPlan{Key: b.group.Scenario.Key, Percent: 100, index: make(map[string]int)}
		part, problem := b.steps(&sub, list, pos+"."+keys[i], fmt.Sprintf("%s.%d.", id, i), source, depth+1)
		if problem != nil {
			return step, cost, problem
		}
		guaranteed := c.kind != "if" || c.condition.Var != "" && !c.condition.dynamic && (i == 0) == c.condition.matched
		if guaranteed {
			maps.Copy(after, b.available)
		}
		// 即时操作在同一个调度线程中提交。移动目标会持续多个物理周期，不能与另一分支争用。
		if c.kind == "parallel" && c.limit > 1 && (part.goal && cost.motion || cost.goal && part.motion) {
			return step, cost, invalidConfig(pos+"."+keys[i], "并行分支会覆盖移动目标，请改用顺序执行或 limit 为 1")
		}
		// 条件的两条路径都要预检，但单次执行只消耗其中一条路径的预算。
		previous := cost.work
		if !guaranteed {
			// 运行时条件可能跳过屏障，只有可静态选定的路径才用于推导名额死锁。
			part.together = 0
		}
		cost.sequence(part)
		if c.kind == "if" {
			cost.work = max(previous, part.work)
		}
		widths = append(widths, part.width)
		c.branches = append(c.branches, sub)
	}
	b.available = after
	if c.kind == "parallel" {
		// 先完成的分支可能来自任意位置，按最宽的 limit 个分支计算峰值。
		slices.Sort(widths)
		cost.width = 0
		for _, n := range widths[len(widths)-c.limit:] {
			cost.width += n
		}
		if cost.width > 4 {
			return step, cost, invalidConfig(pos+".branches", "嵌套并发超过 4")
		}
	}
	cost.work = 1 + cost.work*c.count
	b.group.controls[id] = c
	return step, cost, nil
}
