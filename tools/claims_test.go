package tools_test

// T4.3「只注册不内置」的静态门禁。
//
// D5 的两半，各自一条可执行断言：
//   - 工具侧：host-sdk/tools 只依赖 stdlib + workspace-spec 契约 + 同模块的
//     extension（复用 manifest 加载器）——不得 import 宿主任何包；
//   - 宿主侧：TableProGo 不得 import host-sdk/tools。
// 两者只通过 manifest + 协议交互，谁破谁红。
//
// 用 go/parser 扫 import 而不是 `go list`，是为了让这条断言在没有
// module graph 的环境里也能跑（CI 只 checkout 单个仓时同样有效）。

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// toolAllowed 是 tools 子包唯一可以 import 的工作区包。宿主产品的模块路径是
// `tablepro-go`（不含点），所以"不含点即 stdlib"的判断对它无效，必须点名。
var toolAllowed = map[string]bool{
	// 复用清单加载与校验（同一份 workspace-spec schema）。
	"github.com/Ben-guanzhi/host-sdk/extension": true,
	// 契约与生成的绑定。
	"github.com/Ben-guanzhi/workspace-spec": true,
}

// toolForbidden 是工具侧明确禁止的 import 前缀。
var toolForbidden = []string{
	"tablepro-go",                      // 宿主产品（L4）
	"github.com/Ben-guanzhi/host-sdk/", // 平台服务的其它包（只许 extension 与中性清单层）
	"github.com/Ben-guanzhi/dbcore",    // 内核
}

// toolNeutralAllowed 是工具侧批准的中性契约层（ADR-001 R8 修复，2026-12-08）：
// internal/manifest 是 extension 与 tools 共享的 workspace-spec 清单校验层，
// 不是平台服务本体。tools 只从这里拿 schema 校验，不触达 extension 包；
// 该白名单的存在正是为了让 R8 违规（tools→extension）不再需要存在。
var toolNeutralAllowed = []string{
	"github.com/Ben-guanzhi/host-sdk/internal/manifest",
}

func isStdlib(path string) bool {
	// stdlib 的 import path 第一段不含点。
	first := path
	if i := strings.IndexByte(path, '/'); i >= 0 {
		first = path[:i]
	}
	return !strings.Contains(first, ".")
}

func toolImportAllowed(imp string) bool {
	if isStdlib(imp) {
		return true
	}
	// Neutral manifest layer is checked BEFORE the host-sdk/ prefix ban:
	// it lives under host-sdk/ but is the approved shared contract layer.
	for _, neutral := range toolNeutralAllowed {
		if imp == neutral || strings.HasPrefix(imp, neutral+"/") {
			return true
		}
	}
	for _, bad := range toolForbidden {
		if imp == bad || strings.HasPrefix(imp, bad+"/") {
			return false
		}
	}
	if toolAllowed[imp] || strings.HasPrefix(imp, "github.com/Ben-guanzhi/host-sdk/tools") {
		return true
	}
	if strings.HasPrefix(imp, "github.com/Ben-guanzhi/workspace-spec") {
		return true
	}
	return false
}

// importsOf 返回一个目录下所有 .go 文件的 import 路径（跳过 _test 之外照读，
// 测试代码的 import 也是约束的一部分）。
func importsOf(t *testing.T, root string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			return nil // 解析不了的文件交给编译器报错，这里不重复
		}
		for _, spec := range f.Imports {
			p, uerr := strconv.Unquote(spec.Path.Value)
			if uerr != nil {
				continue
			}
			out[path] = append(out[path], p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

// 工具侧：tools 不得依赖宿主产品，也不得伸手进 host-sdk 的其它包。
func TestToolsDoNotImportHostPackages(t *testing.T) {
	for file, imports := range importsOf(t, ".") {
		for _, imp := range imports {
			if toolImportAllowed(imp) {
				continue
			}
			t.Errorf("%s import 了 %s：工具侧只允许 stdlib、workspace-spec 契约、同模块 tools 与 extension", file, imp)
		}
	}
}

// 宿主侧：TableProGo 不得 import host-sdk/tools。
func TestHostDoesNotImportTools(t *testing.T) {
	host := filepath.Join("..", "..", "TableProGo")
	if _, err := os.Stat(host); err != nil {
		t.Skipf("没有宿主检出（%v），跳过", err)
	}
	for file, imports := range importsOf(t, host) {
		for _, imp := range imports {
			if strings.HasPrefix(imp, "github.com/Ben-guanzhi/host-sdk/tools") {
				t.Errorf("宿主 %s import 了 %s：宿主与工具只通过 manifest + 协议交互", file, imp)
			}
		}
	}
}

// 反向：tools 不得被 host-sdk 的**其它**包 import（只有 tools 自己用 tools）。
func TestHostSDKDoesNotImportTools(t *testing.T) {
	err := filepath.WalkDir("..", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "tools" || strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		for _, imp := range importsOf(t, path)[path] {
			if strings.HasPrefix(imp, "github.com/Ben-guanzhi/host-sdk/tools") {
				t.Errorf("%s import 了 %s：tools 是叶子包，不该被平台服务的其它包依赖", path, imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk host-sdk: %v", err)
	}
}
