package architecture_test

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

const jsonPathPackage = modulePath + "/internal/jsonpath"

var (
	escapedPathCharacter = regexp.MustCompile(`\\.`)
	quotedPathValue      = regexp.MustCompile(`"[^"]*"`)
	unsupportedPathPart  = regexp.MustCompile(`[*?@|<>%~\[\]{}]|\)#|^!|^\.\.|![^=]`)
)

func TestJSONPathsUseSupportedSyntax(t *testing.T) {
	loaded, err := packages.Load(&packages.Config{Dir: repositoryRoot(t), Mode: packages.NeedName | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports}, "./...")
	require.NoError(t, err)
	require.Zero(t, packages.PrintErrors(loaded))
	var unsupported []string
	checked := 0
	for _, pkg := range loaded {
		if pkg.PkgPath == jsonPathPackage {
			continue
		}
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				path, edits, ok := constantJSONPath(pkg.TypesInfo, call)
				if !ok {
					return true
				}
				checked++
				if !supportedJSONPath(path) || edits && !supportedJSONEditPath(path) {
					unsupported = append(unsupported, fmt.Sprintf("%s: %q", pkg.Fset.Position(call.Pos()), path))
				}
				return true
			})
		}
	}
	assert.Empty(t, unsupported, "internal/jsonpath does not implement this path syntax, see docs/JSON_PATHS.md")
	assert.Positive(t, checked, "the check must see calls to internal/jsonpath")
}

func TestSupportedJSONPathSyntax(t *testing.T) {
	for _, path := range []string{"model", "messages.0.content", "tools.#", "messages.-1", `metadata.a\.b\*c`, `input.#(type=="a|b*")`, `messages.#(content.#.signature!="")`, "", ":0"} {
		assert.True(t, supportedJSONPath(path), path)
	}
	for _, path := range []string{"a*", "a.?", "@reverse", "a.@this", "a|b", `a.#(b>1)`, `a.#(b%"x*")`, `a.#(b==1)#`, "a.[b,c]", "{a}", "!true", "..0"} {
		assert.False(t, supportedJSONPath(path), path)
	}
	assert.True(t, supportedJSONEditPath(`messages.0.a\#b`))
	assert.False(t, supportedJSONEditPath(`messages.#(role=="user").content`))
}

func supportedJSONPath(path string) bool {
	return !unsupportedPathPart.MatchString(quotedPathValue.ReplaceAllString(escapedPathCharacter.ReplaceAllString(path, "_"), "_"))
}

func supportedJSONEditPath(path string) bool {
	return !strings.Contains(escapedPathCharacter.ReplaceAllString(path, "_"), "#")
}

func constantJSONPath(info *types.Info, call *ast.CallExpr) (path string, edits, ok bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false, false
	}
	function, ok := info.Uses[selector.Sel].(*types.Func)
	if !ok || function.Pkg() == nil || function.Pkg().Path() != jsonPathPackage {
		return "", false, false
	}
	position := 1
	if function.Signature().Recv() != nil {
		position = 0
	}
	name := function.Name()
	if !strings.HasPrefix(name, "Get") && !strings.HasPrefix(name, "Set") && !strings.HasPrefix(name, "Delete") {
		return "", false, false
	}
	value := info.Types[call.Args[position]].Value
	if value == nil || value.Kind() != constant.String {
		return "", false, false
	}
	return constant.StringVal(value), !strings.HasPrefix(name, "Get"), true
}
