package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

var errExtraConfig = errors.New("cannot verify references across additional configuration sources, review the launch arguments")

func singleManagedConfig(args []string) bool {
	if len(args) == 0 {
		return true
	}
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	identity, ok := coreProcessIdentity(args, cwd)
	if !ok {
		return false
	}
	n := 0
	for _, item := range identity {
		if strings.HasPrefix(item, "config-directory=") {
			return false
		}
		if file, found := strings.CutPrefix(item, "config="); found {
			if file != canonicalProcessPath(resolvePath(headlessCoreConfigFilePath), "") {
				return false
			}
			n++
		}
	}
	return n == 1
}

func validateInstalledReferences(args []string) error {
	if !singleManagedConfig(args) {
		return errExtraConfig
	}
	raw, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if err != nil {
		return err
	}
	return validateRulesetReferences(raw)
}

// Visit only TUN address sets and rule matches, including logical sub-rules. Some
// sing-box versions accept a dangling route rule_set during "check" and fail
// only on startup. Never materialize or rewrite a modified config here.
func validateRulesetReferences(raw []byte) error {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return errors.New("invalid configuration JSON")
	}
	route, _ := doc["route"].(map[string]any)
	defs, ok := route["rule_set"].([]any)
	if !ok && route["rule_set"] != nil {
		return errors.New("route.rule_set: invalidInline")
	}
	tags := map[string]bool{}
	for i, item := range defs {
		def, _ := item.(map[string]any)
		tag, _ := def["tag"].(string)
		if strings.TrimSpace(tag) == "" {
			return fmt.Errorf("route.rule_set[%d].tag: emptyTag", i)
		}
		if tags[tag] {
			return fmt.Errorf("route.rule_set[%d].tag: duplicateTag %q", i, tag)
		}
		tags[tag] = true
	}
	remaining := 50000
	checkTags := func(raw any, path string, allowEmpty bool) error {
		list, multiple := raw.([]any)
		if !multiple {
			list = []any{raw}
		}
		if len(list) == 0 && !allowEmpty {
			return fmt.Errorf("%s: invalidInline", path)
		}
		for i, value := range list {
			remaining--
			if remaining < 0 {
				return fmt.Errorf("%s: analysisLimit", path)
			}
			key := path
			if multiple {
				key += fmt.Sprintf("[%d]", i)
			}
			tag, ok := value.(string)
			if !ok || strings.TrimSpace(tag) == "" {
				return fmt.Errorf("%s: invalidInline", key)
			}
			if !tags[tag] {
				return fmt.Errorf("%s: missingReference %.128q", key, tag)
			}
		}

		return nil
	}
	inbounds, ok := doc["inbounds"].([]any)
	if !ok && doc["inbounds"] != nil {
		return errors.New("inbounds: invalidInline")
	}
	for i, raw := range inbounds {
		inbound, _ := raw.(map[string]any)
		if inbound["type"] != "tun" {
			continue
		}
		for _, field := range []string{"route_address_set", "route_exclude_address_set"} {
			if values, found := inbound[field]; found {
				if err := checkTags(values, fmt.Sprintf("inbounds[%d].%s", i, field), true); err != nil {
					return err
				}
			}
		}
	}
	var walk func(any, string, int) error
	walk = func(node any, path string, depth int) error {
		remaining--
		if remaining < 0 || depth > 64 {
			return fmt.Errorf("%s: analysisLimit", path)
		}
		rule, ok := node.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: invalidInline", path)
		}
		if raw, found := rule["rule_set"]; found {
			if err := checkTags(raw, path+".rule_set", false); err != nil {
				return err
			}
		}
		if raw, found := rule["rules"]; found {
			nested, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("%s.rules: invalidInline", path)
			}
			for i, child := range nested {
				if err := walk(child, fmt.Sprintf("%s.rules[%d]", path, i), depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, section := range []string{"route", "dns"} {
		container, _ := doc[section].(map[string]any)
		rules, ok := container["rules"].([]any)
		if !ok && container["rules"] != nil {
			return fmt.Errorf("%s.rules: invalidInline", section)
		}
		for i, rule := range rules {
			if err := walk(rule, fmt.Sprintf("%s.rules[%d]", section, i), 0); err != nil {
				return err
			}
		}
	}
	return nil
}
