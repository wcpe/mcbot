package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxReferenceDepth = 8
	maxSourceFiles    = 32
)

type fileOptions struct {
	profile string
	values  map[string]string
}

type fragmentSource struct {
	steps []json.RawMessage
	at    string
}

// 在按组展开之前检查全部片段，包括暂时没有调用者的公共片段。
// 只解析引用关系，变量仍由调用方的作用域提供。负值代表正在访问，正值是含自身的最长引用链。
func (lib *configLibrary) validateFragments() *configError {
	heights := make(map[string]int)
	var visit func(string, int) (int, *configError)
	visit = func(name string, depth int) (int, *configError) {
		if h := heights[name]; h != 0 {
			if h < 0 {
				return 0, invalidConfig("", "片段循环引用")
			}
			if depth+h > maxReferenceDepth {
				return 0, invalidConfig("", "片段引用超过 8 层")
			}
			return h, nil
		}
		if depth >= maxReferenceDepth {
			return 0, invalidConfig("", "片段引用超过 8 层")
		}
		fragment, ok := lib.fragments[name]
		if !ok {
			return 0, invalidConfig("", "找不到指定片段")
		}
		heights[name] = -1
		height := 1
		problem := walkReferences(fragment.steps, fragment.at, func(ref string, at string) *configError {
			child, err := visit(ref, depth+1)
			if err != nil {
				if err.At == "" {
					err.At = at
				}
				return err
			}
			height = max(height, child+1)
			return nil
		})
		heights[name] = height
		return height, problem
	}
	for _, name := range slices.Sorted(maps.Keys(lib.fragments)) {
		if _, problem := visit(name, 0); problem != nil {
			return problem
		}
	}
	return nil
}

func walkReferences(steps []json.RawMessage, at string, visit func(string, string) *configError) *configError {
	for i, raw := range steps {
		pos := fmt.Sprintf("%s[%d]", at, i)
		var node struct {
			Use               string
			Steps, Then, Else []json.RawMessage
			Branches          [][]json.RawMessage
		}
		if json.Unmarshal(raw, &node) != nil {
			return invalidConfig(pos, "片段步骤无效")
		}
		if node.Use != "" {
			if problem := visit(node.Use, pos+".use"); problem != nil {
				return problem
			}
		}
		for _, list := range []struct {
			key      string
			children []json.RawMessage
		}{
			{"steps", node.Steps}, {"then", node.Then}, {"else", node.Else},
		} {
			if len(list.children) > 0 {
				if problem := walkReferences(list.children, pos+"."+list.key, visit); problem != nil {
					return problem
				}
			}
		}
		for j, branch := range node.Branches {
			if problem := walkReferences(branch, fmt.Sprintf("%s.branches[%d]", pos, j), visit); problem != nil {
				return problem
			}
		}
	}
	return nil
}

type configLibrary struct {
	root      *os.Root
	files     int
	bytes     int
	active    []os.FileInfo
	profiles  map[string]fileProfile
	fragments map[string]fragmentSource
	vars      variableScope
}

func newConfigLibrary(root *os.Root) *configLibrary {
	return &configLibrary{root: root, profiles: make(map[string]fileProfile), fragments: make(map[string]fragmentSource), vars: make(variableScope)}
}

func loadConfig(path string) (*filePlan, *configError) {
	return loadConfigWithOptions(path, fileOptions{})
}

func loadConfigWithOptions(path string, options fileOptions) (*filePlan, *configError) {
	// 以入口目录为唯一根，后续打开通过 os.Root 约束符号链接，不依赖进程当前目录。
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, &configError{"CONFIG_READ", "$", "无法打开配置目录"}
	}
	defer root.Close()
	lib := newConfigLibrary(root)
	entry, problem := lib.read(filepath.Base(path), "$", 0)
	if problem != nil {
		return nil, problem
	}
	return lib.plan(entry, options)
}

func parseConfig(data []byte, ext string) (*filePlan, *configError) {
	return parseConfigWithOptions(data, ext, fileOptions{})
}

func parseConfigWithOptions(data []byte, ext string, options fileOptions) (*filePlan, *configError) {
	entry, problem := decodeConfig(data, ext)
	if problem != nil {
		return nil, problem
	}
	lib := newConfigLibrary(nil)
	if problem := lib.collect(entry, "", "$", 0); problem != nil {
		return nil, problem
	}
	return lib.plan(entry, options)
}

func (lib *configLibrary) read(name, at string, depth int) (*fileConfig, *configError) {
	if depth > maxReferenceDepth || lib.files >= maxSourceFiles {
		return nil, invalidConfig(at, "引用深度超过 8 或文件总数超过 32")
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !filepath.IsLocal(name) || strings.Contains(name, ":") || (ext != ".yaml" && ext != ".yml" && ext != ".json") {
		return nil, invalidConfig(at, "只允许入口目录内的本地 YAML 或 JSON 文件")
	}
	info, err := lib.root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, &configError{"CONFIG_READ", at, "文件缺失、越界或不是普通文件"}
	}
	f, err := lib.root.Open(name)
	if err != nil {
		return nil, &configError{"CONFIG_READ", at, "无法打开配置文件"}
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, invalidConfig(at, "配置文件已变化")
	}
	if slices.ContainsFunc(lib.active, func(parent os.FileInfo) bool { return os.SameFile(parent, current) }) {
		return nil, invalidConfig(at, "配置文件循环引用")
	}
	lib.files++
	lib.active = append(lib.active, current)
	defer func() { lib.active = lib.active[:len(lib.active)-1] }()
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxConfigSize-lib.bytes+1)))
	if err != nil {
		return nil, &configError{"CONFIG_READ", at, "无法读取配置文件"}
	}
	lib.bytes += len(raw)
	if lib.bytes > maxConfigSize {
		return nil, invalidConfig(at, "配置及引用文件合计超过 1 MiB")
	}
	doc, problem := decodeConfig(raw, ext)
	if problem != nil {
		if at != "$" {
			if strings.HasPrefix(problem.At, "$") {
				problem.At = at + strings.TrimPrefix(problem.At, "$")
			} else {
				problem.At = at + " (" + problem.At + ")"
			}
		}
		return nil, problem
	}
	if depth > 0 && !doc.Library {
		return nil, invalidConfig(at+".library", "引用文件必须声明 library 为 true")
	}
	if problem := lib.collect(doc, filepath.Dir(name), at, depth); problem != nil {
		return nil, problem
	}
	return doc, nil
}

func (lib *configLibrary) collect(doc *fileConfig, dir, at string, depth int) *configError {
	for i, ref := range doc.Include {
		path := fmt.Sprintf("%s.include[%d]", at, i)
		if lib.root == nil || strings.HasPrefix(ref, "/") || strings.ContainsAny(ref, "\\:\x00") {
			return invalidConfig(path, "只允许以 / 分隔的相对文件引用")
		}
		if _, problem := lib.read(filepath.Join(dir, ref), path, depth+1); problem != nil {
			return problem
		}
	}
	for i, v := range doc.Profiles {
		pos := fmt.Sprintf("%s.profiles[%d]", at, i)
		if _, dup := lib.profiles[v.Name]; dup {
			return invalidConfig(pos+".name", "画像重名")
		}
		if _, problem := v.Value.build(pos + ".value"); problem != nil {
			return problem
		}
		lib.profiles[v.Name] = v.Value
	}
	for i, v := range doc.Fragments {
		pos := fmt.Sprintf("%s.fragments[%d]", at, i)
		if _, dup := lib.fragments[v.Name]; dup {
			return invalidConfig(pos+".name", "片段重名")
		}
		lib.fragments[v.Name] = fragmentSource{v.Steps, pos + ".steps"}
	}
	return lib.vars.overlay(doc.Vars, at+".vars")
}
