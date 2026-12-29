package main

import (
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type variableDefs map[string]json.RawMessage

type variableValue struct {
	text    string
	fromEnv bool
}

type variableScope map[string]variableValue
type fileVariables map[string]string

var variableName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,31}$`)

func (vars variableScope) clone() variableScope { return maps.Clone(vars) }

func validVariable(s string) bool {
	return len(s) <= 1024 && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n") && !strings.Contains(s, "{{") && !strings.Contains(s, "}}")
}

func (vars variableScope) overlay(defs variableDefs, at string) *configError {
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		raw := defs[name]
		var value variableValue
		switch raw[0] {
		case '{':
			var ref struct {
				Env string `json:"env"`
			}
			if json.Unmarshal(raw, &ref) != nil || !strings.HasPrefix(ref.Env, "MCBOT_VAR_") {
				return invalidConfig(at, "环境变量引用无效")
			}
			value.text, value.fromEnv = os.LookupEnv(ref.Env)
			if !value.fromEnv || value.text == "" {
				return invalidConfig(at, "引用的环境变量未设置或为空")
			}
		case '"':
			if json.Unmarshal(raw, &value.text) != nil {
				return invalidConfig(at, "变量值无效")
			}
		default:
			value.text = string(raw)
		}
		if !validVariable(value.text) {
			return invalidConfig(at, "变量过长、含控制字符或尝试递归展开")
		}
		if vars[name].fromEnv && !value.fromEnv {
			return invalidConfig(at, "环境变量引用不能被明文覆盖")
		}
		vars[name] = value
		if len(vars) > 64 {
			return invalidConfig(at, "变量数量超过 64")
		}
	}
	return nil
}

// 分组先独立复制，再应用命令行覆盖。仅允许覆盖已声明的非敏感变量。
func (vars variableScope) resolve(options fileOptions) (fileVariables, *configError) {
	out := make(fileVariables, len(vars))
	for name, value := range vars {
		out[name] = value.text
	}
	for name, value := range options.values {
		def, ok := vars[name]
		if !ok || def.fromEnv || !validVariable(value) {
			return nil, invalidConfig("--set", "变量未声明、引用了环境变量或覆盖值无效")
		}
		out[name] = value
	}
	return out, nil
}

// 只对指定的标量做一次模板替换，不把替换结果当成 YAML、JSON 或 Worker 模板执行。
func (vars fileVariables) expand(input, at string) (string, *configError) {
	if !strings.Contains(input, "{{") && !strings.Contains(input, "}}") {
		return input, nil
	}
	missing := false
	text := templateVar.ReplaceAllStringFunc(input, func(token string) string {
		key := strings.TrimSpace(token[2 : len(token)-2])
		v, ok := vars[key]
		if !ok {
			missing = true
		}
		return v
	})
	if missing || strings.Contains(text, "{{") || strings.Contains(text, "}}") {
		return "", invalidConfig(at, "变量未定义或模板语法无效")
	}
	return text, nil
}
