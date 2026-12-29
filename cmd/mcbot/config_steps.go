package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// 展开时保留定义位置与调用位置，运行错误据此回指原始文件，不向外暴露自定义标识。
type stepBuilder struct {
	lib           *configLibrary
	vars          fileVariables
	actions       ipcActionSet
	group         *groupPlan
	remaining     int
	maxConcurrent int
	available     map[string]string
	declared      map[string]bool
}

func (b *stepBuilder) compile(raw []json.RawMessage) *configError {
	b.group.controls = make(map[string]*controlPlan)
	b.available = make(map[string]string)
	b.declared = make(map[string]bool)
	b.remaining = 100
	cost, problem := b.steps(&b.group.Scenario, raw, "$.scenario.steps", "", "", 0)
	b.group.together = cost.together
	return problem
}

func (b *stepBuilder) steps(plan *scenarioPlan, raw []json.RawMessage, at, prefix, source string, depth int) (stepCost, *configError) {
	var total stepCost
	ids := make(map[string]bool)
	for i, data := range raw {
		pos := fmt.Sprintf("%s[%d]", at, i)
		var ref struct{ ID, Use, Type string }
		if json.Unmarshal(data, &ref) != nil {
			return total, invalidConfig(pos, "步骤无效")
		}
		if ids[ref.ID] {
			return total, invalidConfig(pos+".id", "步骤标识重复")
		}
		ids[ref.ID] = true
		id := prefix + ref.ID
		if ref.Use != "" {
			fragment, ok := b.lib.fragments[ref.Use]
			if !ok {
				return total, invalidConfig(pos+".use", "找不到指定片段")
			}
			cost, problem := b.steps(plan, fragment.steps, fragment.at, id+".", source+pos+".use -> ", depth)
			if problem != nil {
				problem.At = pos + ".use -> " + problem.At
				return total, problem
			}
			total.sequence(cost)
		} else {
			if b.remaining == 0 {
				return total, invalidConfig(pos, "展开后步骤超过 100")
			}
			b.remaining--
			var step scenarioStep
			var problem *configError
			var cost stepCost
			switch ref.Type {
			case "wait_response":
				step, problem = b.response(data, id, pos)
				cost = actionCost(step)
				cost.work = step.MaxAttempts
			case "barrier":
				step, problem = b.barrier(data, id, pos)
				cost = actionCost(step)
				cost.together = b.group.barriers[id]
			case "sequence", "parallel", "if", "repeat":
				step, cost, problem = b.control(data, id, pos, source, depth)
			default:
				step, problem = b.action(data, id, pos)
				cost = actionCost(step)
			}
			if problem != nil {
				return total, problem
			}
			step.ID = id
			plan.index[id] = len(plan.Steps)
			plan.Steps = append(plan.Steps, step)
			b.group.Sources[id] = source + pos
			total.sequence(cost)
		}
		if total.work > 1024 {
			return total, invalidConfig(pos, "每名 Bot 最多执行 1024 个步骤")
		}
	}
	return total, nil
}

func (b *stepBuilder) action(data json.RawMessage, id, at string) (scenarioStep, *configError) {
	var binding boundStep
	step, problem := binding.prepare(b, data, at)
	if problem == nil && len(binding.variables) > 0 {
		if b.group.bindings == nil {
			b.group.bindings = make(map[string]*boundStep)
		}
		binding.raw = data
		binding.vars = b.vars
		binding.actions = b.actions
		b.group.bindings[id] = &binding
	}
	return step, problem
}

func (binding *boundStep) prepare(b *stepBuilder, data json.RawMessage, at string) (scenarioStep, *configError) {
	var input fileStep
	if bytes.Contains(data, []byte("{{")) {
		// 此时文档已通过结构校验。替换仅作用于参数，随后再按同一动作 Schema 核对数值范围。
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		var fields map[string]any
		if d.Decode(&fields) != nil {
			return scenarioStep{}, invalidConfig(at, "步骤无效")
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			text, ok := fields[name].(string)
			if !ok || !strings.Contains(text, "{{") {
				continue
			}
			values := b.vars
			if len(b.available) > 0 {
				// 预检只验证参数的形状和允许类型。记录依赖项，在动作真正启动时
				// 使用本连接的捕获值重新走一遍 Schema 和动作校验，不能执行预检值。
				for _, token := range templateVar.FindAllStringSubmatch(text, -1) {
					key := token[1]
					kind, ok := b.available[key]
					if !ok {
						continue
					}
					if name == "timeoutMs" || name != "command" && !numericBinding(name, kind) {
						return scenarioStep{}, invalidConfig(at+"."+name, "捕获变量类型与动作参数不兼容")
					}
					if name == "command" && !commandArgument(text, token[0]) {
						return scenarioStep{}, invalidConfig(at+".command", "响应只能绑定命令参数")
					}
					if binding.variables == nil {
						binding.variables = make(map[string]string)
					}
					binding.variables[key] = name
					values = maps.Clone(values)
					values[key] = "1"
				}
			}
			expanded, problem := values.expand(text, at+"."+name)
			if problem != nil {
				return scenarioStep{}, problem
			}
			if name == "command" {
				fields[name] = expanded
			} else {
				num, problem := configNumber(expanded, at+"."+name)
				if problem != nil {
					return scenarioStep{}, problem
				}
				fields[name] = num
			}
		}
		schema, err := actionSchema()
		if err != nil {
			return scenarioStep{}, invalidConfig(at, "无法加载动作 Schema")
		}
		if err := schema.Validate(fields); err != nil {
			problem := configKeyPositions(nil).schemaProblem(err.(*jsonschema.ValidationError))
			problem.At = at + strings.TrimPrefix(problem.At, "$")
			return scenarioStep{}, problem
		}
		data, err = json.Marshal(fields)
		if err != nil {
			return scenarioStep{}, invalidConfig(at, "展开步骤失败")
		}
	}
	if json.Unmarshal(data, &input) != nil {
		return scenarioStep{}, invalidConfig(at, "步骤字段无效")
	}
	return input.prepare(b.actions, at)
}
