// Package apishape compares the answers of real apps with what our fakes send and
// what our clients read.
//
// A [Recording] holds the names and types of the fields that a real app sent, and
// never their values, so it can be published. Tests use the recordings in
// recorded/ and need no real app. `make lab:record` saves a new one.
package apishape

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// The JSON types. An integer is a number that was written without a fraction.
const (
	typeObject  = "object"
	typeArray   = "array"
	typeString  = "string"
	typeBool    = "bool"
	typeNumber  = "number"
	typeInteger = "integer"
	typeNull    = "null"
)

// Shape holds the types seen at each path of an answer, such as "string|null" at
// "[].collection.title". The path of the answer itself is ".".
type Shape map[string]string

// fieldName matches what the apps use as field names. Anything else could be data
// that is used as a key, such as a title.
var fieldName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,40}$`)

// add merges the fields and types of a JSON answer into the shape.
func (s Shape) add(answer []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(answer))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("parse the answer: %w", err)
	}
	return s.addValue("", value)
}

func (s Shape) addValue(path string, value any) error {
	switch v := value.(type) {
	case map[string]any:
		s.addType(path, typeObject)
		for name, field := range v {
			if !fieldName.MatchString(name) {
				return fmt.Errorf("a field name below %q may be data, so nothing is saved", display(path))
			}
			if err := s.addValue(path+"."+name, field); err != nil {
				return err
			}
		}
	case []any:
		s.addType(path, typeArray)
		for _, item := range v {
			if err := s.addValue(path+"[]", item); err != nil {
				return err
			}
		}
	case string:
		s.addType(path, typeString)
	case bool:
		s.addType(path, typeBool)
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			s.addType(path, typeNumber)
		} else {
			s.addType(path, typeInteger)
		}
	case nil:
		s.addType(path, typeNull)
	}
	return nil
}

func (s Shape) addType(path, kind string) {
	path = display(path)
	types := s.types(path)
	if !slices.Contains(types, kind) {
		types = append(types, kind)
	}
	if slices.Contains(types, typeNumber) {
		types = slices.DeleteFunc(types, func(t string) bool { return t == typeInteger })
	}
	slices.Sort(types)
	s[path] = strings.Join(types, "|")
}

func (s Shape) types(path string) []string {
	if s[path] == "" {
		return nil
	}
	return strings.Split(s[path], "|")
}

// display returns the path as it is saved.
func display(path string) string {
	if path == "" || path == "." {
		return "."
	}
	return strings.TrimPrefix(path, ".")
}

// FakeDifferences returns what a fake sends but the real app does not, as a
// description by path. Fields that only the real app sends are not listed.
func (s Shape) FakeDifferences(fake Shape) map[string]string {
	return s.differences(fake, func(sent, faked []string) bool {
		return !slices.ContainsFunc(faked, func(t string) bool {
			return !slices.Contains(sent, t) && (t != typeInteger || !slices.Contains(sent, typeNumber))
		})
	})
}

// ClientDifferences returns what a client reads into the given value but the real app
// does not send, or sends with a type that does not fit, as a description by path.
func (s Shape) ClientDifferences(into any) map[string]string {
	read := Shape{}
	read.addGoType("", reflect.TypeOf(into))
	return s.differences(read, func(sent, read []string) bool {
		return !slices.ContainsFunc(sent, func(t string) bool {
			return t != typeNull && !slices.Contains(read, t) && (t != typeInteger || !slices.Contains(read, typeNumber))
		})
	})
}

// Unexpected describes the differences that are not known, and the known ones that are
// gone, so that the list of known differences stays correct. Both are by path.
func Unexpected(found, known map[string]string) []string {
	var unexpected []string
	for path, description := range found {
		if known[path] == "" {
			unexpected = append(unexpected, path+": "+description)
		}
	}
	for path := range known {
		if found[path] == "" {
			unexpected = append(unexpected, path+": no longer differs, so remove it from the known differences")
		}
	}
	slices.Sort(unexpected)
	return unexpected
}

func (s Shape) differences(other Shape, fits func(sent, other []string) bool) map[string]string {
	found := map[string]string{}
	for path := range other {
		switch {
		case s[path] == "":
			// Only name the field itself, not everything inside it.
			if parent := parentOf(path); parent == "" || s[parent] != "" {
				found[path] = "not sent by the real app"
			}
		case !fits(s.types(path), other.types(path)):
			found[path] = fmt.Sprintf("%s, but the real app sends %s", other[path], s[path])
		}
	}
	return found
}

// parentOf returns the path of the object or array that holds path.
func parentOf(path string) string {
	if path == "." {
		return ""
	}
	if parent, ok := strings.CutSuffix(path, "[]"); ok {
		return display(parent)
	}
	return display(path[:max(strings.LastIndex(path, "."), 0)])
}

// addGoType adds the fields that encoding/json fills in for a type.
func (s Shape) addGoType(path string, t reflect.Type) {
	switch t.Kind() { //nolint:exhaustive // The others panic, so that no field is skipped
	case reflect.Pointer:
		s.addGoType(path, t.Elem())
	case reflect.Slice:
		s.addType(path, typeArray)
		s.addGoType(path+"[]", t.Elem())
	case reflect.Struct:
		s.addType(path, typeObject)
		for i := range t.NumField() {
			name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			if name == "" {
				panic(fmt.Sprintf("apishape: %s.%s has no JSON name", t, t.Field(i).Name))
			}
			s.addGoType(path+"."+name, t.Field(i).Type)
		}
	case reflect.String:
		s.addType(path, typeString)
	case reflect.Bool:
		s.addType(path, typeBool)
	case reflect.Int, reflect.Int64:
		s.addType(path, typeInteger)
	case reflect.Float64:
		s.addType(path, typeNumber)
	default:
		panic(fmt.Sprintf("apishape: cannot compare %s at %s", t, display(path)))
	}
}
