//go:build standalone

package standalone

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	modulePath = "github.com/wcpe/mcbot"
	candidate  = "v0.0.0-standalone"
)

func fileURL(dir string) string {
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(dir), "/")}).String()
}

// 以临时文件代理提供当前平台实际编译的候选源码，消费端不写 replace，也不依赖 Git 检出目录。
func checkConsumer(t *testing.T, root, wantProto string) {
	t.Helper()
	tmp := t.TempDir()
	proxy := filepath.Join(tmp, "proxy")
	versions := filepath.Join(proxy, modulePath, "@v")
	if err := os.MkdirAll(versions, 0o700); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(versions, candidate)
	writeFile(t, filepath.Join(versions, "list"), []byte(candidate+"\n"))
	mod := readFile(t, filepath.Join(root, "go.mod"))
	sum := readFile(t, filepath.Join(root, "go.sum"))
	writeFile(t, base+".mod", mod)
	writeFile(t, base+".info", []byte(`{"Version":"`+candidate+`","Time":"2000-01-01T00:00:00Z"}`))
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		entry, err := z.Create(modulePath + "@" + candidate + "/" + filepath.ToSlash(name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("go.mod", mod)
	add("go.sum", sum)
	src, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	list := command(t, root, "", "go", "list", "-mod=readonly", "-json=Dir,GoFiles,EmbedFiles", "./...")
	packages := json.NewDecoder(bytes.NewReader(list))
	for packages.More() {
		var p struct {
			Dir                 string
			GoFiles, EmbedFiles []string
		}
		if err := packages.Decode(&p); err != nil {
			t.Fatal(err)
		}
		for _, name := range append(p.GoFiles, p.EmbedFiles...) {
			path := filepath.Join(p.Dir, name)
			rel, err := filepath.Rel(src, path)
			if err != nil || !filepath.IsLocal(rel) {
				t.Fatalf("非法模块文件 %q", path)
			}
			add(rel, readFile(t, path))
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, base+".zip", buf.Bytes())

	// 隔离同名候选版本的缓存。真实依赖仅从已核验的模块缓存读取，沿用仓库校验和。
	cache := strings.TrimSpace(string(command(t, root, "", "go", "env", "GOMODCACHE")))
	goVersion := strings.TrimSpace(string(command(t, root, "", "go", "list", "-m", "-f", "{{.GoVersion}}")))
	t.Setenv("GOMODCACHE", filepath.Join(tmp, "modules"))
	t.Setenv("GOFLAGS", "-modcacherw")
	t.Setenv("GOPROXY", fileURL(proxy)+","+fileURL(filepath.Join(cache, "cache", "download")))
	t.Setenv("GONOPROXY", "none")
	t.Setenv("GONOSUMDB", modulePath)
	writeFile(t, filepath.Join(tmp, "go.mod"), []byte("module example.org/consumer\n\ngo "+goVersion+"\n\nrequire "+modulePath+" "+candidate+"\n"))
	writeFile(t, filepath.Join(tmp, "go.sum"), sum)
	writeFile(t, filepath.Join(tmp, "consumer_test.go"), readFile(t, "testdata/consumer_test.go"))
	t.Log(string(command(t, tmp, "", "go", "test", "-mod=mod", "-count=1", ".")))

	t.Run("Install", func(t *testing.T) {
		binDir := filepath.Join(tmp, "bin")
		t.Setenv("GOBIN", binDir)
		// 由消费模块锁定候选版本。带 @版本 的安装会忽略该模块及已核验的 go.sum。
		command(t, tmp, "", "go", "install", "-trimpath", "-mod=mod", modulePath+"/cmd/mcbot")
		ext := strings.TrimSpace(string(command(t, tmp, "", "go", "env", "GOEXE")))
		checkCLI(t, filepath.Join(binDir, "mcbot"+ext), wantProto, "module", candidate)
	})
}
