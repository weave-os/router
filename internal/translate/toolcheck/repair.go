package toolcheck

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

const maxRepairPasses = 3

func repairArgs(schema *jsonschema.Schema, args string, verr error) (out string, actions []string) {
	document := newArgumentDocument(args)
	out = args
	current := verr
	for pass := 0; pass < maxRepairPasses; pass++ {
		var validationErr *jsonschema.ValidationError
		if !errors.As(current, &validationErr) {
			return out, actions
		}
		passActions := applyLeafRepairs(document, validationErr)
		if document.failed {
			return args, nil
		}
		if len(passActions) == 0 {
			return out, actions
		}
		actions = append(actions, passActions...)
		out = document.materialize()
		current = validate(schema, out)
		if current == nil {
			return out, actions
		}
	}
	return out, actions
}

func repairPaths(document *argumentDocument, leaves []*jsonschema.ValidationError) [][]string {
	paths := make([][]string, len(leaves))
	for i, leaf := range leaves {
		switch leaf.ErrorKind.(type) {
		case *kind.AdditionalProperties, *kind.Type:
			paths[i] = document.editPath(leaf.InstanceLocation)
		}
	}
	return paths
}

func applyLeafRepairs(document *argumentDocument, verr *jsonschema.ValidationError) (actions []string) {
	leaves := collectLeaves(verr, nil)
	paths := repairPaths(document, leaves)
	for i, leaf := range leaves {
		path := paths[i]
		node := document.nodeAt(path)
		if node == nil {
			continue
		}
		switch k := leaf.ErrorKind.(type) {
		case *kind.AdditionalProperties:
			if node.kind != argumentObject {
				continue
			}
			for _, prop := range k.Properties {
				target := make([]string, len(path)+1)
				copy(target, path)
				target[len(path)] = memberToken(prop)
				if _, ok := document.delete(target); ok {
					actions = append(actions, "drop_unknown_key")
				}
			}
		case *kind.Type:
			if len(leaf.InstanceLocation) == 0 {
				continue
			}
			if action, ok := coerceValue(document, path, node, k); ok {
				actions = append(actions, action)
			}
		}
	}
	return actions
}

func coerceValue(document *argumentDocument, path []string, value *argumentNode, k *kind.Type) (action string, ok bool) {
	var wantNumber, wantInteger, wantBool, wantString, wantArray bool
	for _, wantedType := range k.Want {
		switch wantedType {
		case "number":
			wantNumber = true
		case "integer":
			wantInteger = true
		case "boolean":
			wantBool = true
		case "string":
			wantString = true
		case "array":
			wantArray = true
		}
	}

	if value.kind == argumentString {
		s := value.stringValue
		if wantNumber || wantInteger {
			if wantInteger {
				if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
					if document.replace(path, strconv.FormatInt(n, 10)) {
						return "coerce_string_to_number", true
					}
				}
			} else if number, ok := finiteNumberLiteral(s); ok {
				if document.replace(path, number) {
					return "coerce_string_to_number", true
				}
			}
		}
		if wantBool {
			if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
				if document.replace(path, strconv.FormatBool(b)) {
					return "coerce_string_to_bool", true
				}
			}
		}
	}
	if wantString && (value.kind == argumentNumber || value.kind == argumentBoolean) {
		if document.replace(path, quoteArgumentString(value.raw)) {
			return "coerce_to_string", true
		}
	}
	if wantArray && value.kind != argumentArray {
		if document.wrap(path, value) {
			return "wrap_scalar_in_array", true
		}
	}
	return "", false
}

func finiteNumberLiteral(s string) (string, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", false
	}
	return strconv.FormatFloat(f, 'f', -1, 64), true
}

func collectLeaves(verr *jsonschema.ValidationError, acc []*jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(verr.Causes) == 0 {
		return append(acc, verr)
	}
	for _, c := range verr.Causes {
		acc = collectLeaves(c, acc)
	}
	return acc
}
