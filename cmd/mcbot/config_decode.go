package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"go.yaml.in/yaml/v3"
)

// 编辑器与进程读取同一份约束。只编译内嵌资源，配置不能指定外部 Schema。
//
//go:embed scenario.schema.json
var configSchemaJSON []byte

func compileConfigSchema(fragment string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(configSchemaJSON))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	const uri = "urn:mcbot:scenario:1"
	if err := c.AddResource(uri, doc); err != nil {
		return nil, err
	}
	return c.Compile(uri + fragment)
}

var configSchema = sync.OnceValues(func() (*jsonschema.Schema, error) { return compileConfigSchema("") })
var actionSchema = sync.OnceValues(func() (*jsonschema.Schema, error) { return compileConfigSchema("#/$defs/action") })
var addressSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileConfigSchema("#/properties/server/properties/address/anyOf/0")
})

const maxConfigSize = 1 << 20

// 诊断只包含固定字段路径、数组下标和位置，不传递用户文件路径、解析器原文或值。
type configError struct {
	Code    string `json:"code"`
	At      string `json:"at"`
	Message string `json:"message"`
}

func (e *configError) Error() string { return e.Code + " " + e.At + " " + e.Message }

func invalidConfig(at, message string) *configError {
	return &configError{"CONFIG_INVALID", at, message}
}

func decodeConfig(data []byte, ext string) (*fileConfig, *configError) {
	if len(data) > maxConfigSize || !utf8.Valid(data) {
		return nil, invalidConfig("$", "配置必须是至多 1 MiB 的 UTF-8 文本")
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	keys := make(configKeyPositions)
	var doc any
	var problem *configError
	switch ext {
	case ".json":
		if !json.Valid(data) {
			var raw json.RawMessage
			if e, ok := json.Unmarshal(data, &raw).(*json.SyntaxError); ok {
				return nil, invalidConfig(fmt.Sprintf("byte %d", e.Offset), "JSON 语法错误或存在多余文档")
			}
			return nil, invalidConfig("$", "JSON 语法错误")
		}
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		doc, problem = keys.jsonDocument(d, 0)
	case ".yaml", ".yml":
		d := yaml.NewDecoder(bytes.NewReader(data))
		var root, extra yaml.Node
		if err := d.Decode(&root); err != nil || len(root.Content) != 1 {
			return nil, invalidConfig("$", "YAML 语法错误或文档为空")
		}
		if d.Decode(&extra) != io.EOF {
			return nil, invalidConfig("$", "只允许一个 YAML 文档")
		}
		doc, problem = keys.yamlDocument(root.Content[0], 0)
	default:
		return nil, invalidConfig("$", "仅支持 .json、.yaml 或 .yml")
	}
	if problem != nil {
		return nil, problem
	}
	schema, err := configSchema()
	if err != nil {
		return nil, &configError{"SCHEMA_ERROR", "$", "无法加载内嵌 Schema"}
	}
	if err := schema.Validate(doc); err != nil {
		return nil, keys.schemaProblem(err.(*jsonschema.ValidationError))
	}
	// 通用文档仅用于形状验证。执行层只接收类型化参数和已有场景计划。
	raw, err := json.Marshal(doc)
	var cfg fileConfig
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return nil, invalidConfig("$", "字段类型或数值范围无效")
	}
	return &cfg, nil
}

// 未知键本身也可能包含隐私。只保存位置，同名键出现在多个对象时只报告所属对象。
type configKeyPositions map[string]string

func (keys configKeyPositions) record(name, pos string) {
	if _, seen := keys[name]; seen {
		pos = ""
	}
	keys[name] = pos
}

func (keys configKeyPositions) schemaProblem(e *jsonschema.ValidationError) *configError {
	for len(e.Causes) > 0 {
		e = e.Causes[0]
	}
	parts := e.InstanceLocation
	// unevaluatedProperties 的错误位置末尾包含用户自定义键名。
	var pos string
	if _, unknown := e.ErrorKind.(*kind.FalseSchema); unknown && len(parts) > 0 {
		pos = keys[parts[len(parts)-1]]
		parts = parts[:len(parts)-1]
	}
	at := "$"
	for _, part := range parts {
		if strings.HasSuffix(at, ".vars") {
			break // 用户命名的变量不能进入诊断。
		}
		if _, err := strconv.Atoi(part); err == nil {
			at += "[" + part + "]"
		} else {
			at += "." + part
		}
	}
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		return invalidConfig(at+"."+k.Missing[0], "缺少必填字段")
	case *kind.AdditionalProperties:
		pos = keys[k.Properties[0]]
	case *kind.FalseSchema:
	default:
		return invalidConfig(at, "类型、取值或步骤参数不符合场景 Schema")
	}
	if pos != "" {
		at += " (" + pos + ")"
	}
	return invalidConfig(at, "存在未知字段")
}

// JSON 和 YAML 使用相同的十进制数值规则，并在交给 Schema 前排除溢出。
func configNumber(s, at string) (json.Number, *configError) {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || !json.Valid([]byte(s)) {
		return "", invalidConfig(at, "需要有限十进制数")
	}
	// Schema 需要按十进制原值检查范围和整数性。先转 float64 会把接近整数的
	// 小数舍入，导致时长、协议号和槽位等整数参数绕过校验。
	if !strings.ContainsAny(s, ".eE") {
		return json.Number(s), nil
	}
	if n == 0 {
		mantissa, _, _ := strings.Cut(strings.ToLower(s), "e")
		if strings.Trim(mantissa, "-0.") != "" {
			return "", invalidConfig(at, "数值过小，无法表示")
		}
		return json.Number("0"), nil
	}
	exact, ok := new(big.Rat).SetString(s)
	if !ok {
		return "", invalidConfig(at, "数值超出范围")
	}
	// encoding/json 解码到整数时要求整数字面量，统一 1e3 和 1000.0 等写法。
	if exact.IsInt() {
		return json.Number(exact.Num().String()), nil
	}
	return json.Number(s), nil
}

// encoding/json 默认保留最后一个同名字段。逐个读取已通过语法检查的键，包含转义后的重名。
func (keys configKeyPositions) jsonDocument(d *json.Decoder, depth int) (any, *configError) {
	if depth > 32 {
		return nil, invalidConfig("$", "嵌套超过 32 层")
	}
	token, err := d.Token()
	if err != nil {
		return nil, invalidConfig("$", "JSON 语法错误")
	}
	switch token {
	case json.Delim('{'):
		m := make(map[string]any)
		for d.More() {
			key, _ := d.Token()
			name := key.(string)
			if _, exists := m[name]; exists {
				return nil, invalidConfig(fmt.Sprintf("byte %d", d.InputOffset()), "字段重复")
			}
			keys.record(name, fmt.Sprintf("byte %d", d.InputOffset()))
			v, problem := keys.jsonDocument(d, depth+1)
			if problem != nil {
				return nil, problem
			}
			m[name] = v
		}
		_, _ = d.Token()
		return m, nil
	case json.Delim('['):
		list := []any{}
		for d.More() {
			v, problem := keys.jsonDocument(d, depth+1)
			if problem != nil {
				return nil, problem
			}
			list = append(list, v)
		}
		_, _ = d.Token()
		return list, nil
	}
	if n, ok := token.(json.Number); ok {
		return configNumber(string(n), fmt.Sprintf("byte %d", d.InputOffset()))
	}
	return token, nil
}

func (keys configKeyPositions) yamlDocument(n *yaml.Node, depth int) (any, *configError) {
	at := fmt.Sprintf("line %d:%d", n.Line, n.Column)
	if depth > 32 || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 {
		return nil, invalidConfig(at, "不允许锚点、显式标签或超过 32 层嵌套")
	}
	switch n.Kind {
	case yaml.MappingNode:
		m := make(map[string]any)
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || key.Anchor != "" || key.Style&yaml.TaggedStyle != 0 {
				return nil, invalidConfig(fmt.Sprintf("line %d:%d", key.Line, key.Column), "字段名必须是普通字符串")
			}
			if _, exists := m[key.Value]; exists {
				return nil, invalidConfig(fmt.Sprintf("line %d:%d", key.Line, key.Column), "字段重复")
			}
			keys.record(key.Value, fmt.Sprintf("line %d:%d", key.Line, key.Column))
			v, problem := keys.yamlDocument(n.Content[i+1], depth+1)
			if problem != nil {
				return nil, problem
			}
			m[key.Value] = v
		}
		return m, nil
	case yaml.SequenceNode:
		list := make([]any, 0, len(n.Content))
		for _, child := range n.Content {
			v, problem := keys.yamlDocument(child, depth+1)
			if problem != nil {
				return nil, problem
			}
			list = append(list, v)
		}
		return list, nil
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!str":
			return n.Value, nil
		case "!!int", "!!float":
			return configNumber(n.Value, at)
		case "!!null":
			return nil, nil
		case "!!bool":
			return strings.EqualFold(n.Value, "true"), nil
		}
	}
	return nil, invalidConfig(at, "不支持的 YAML 类型或别名")
}
