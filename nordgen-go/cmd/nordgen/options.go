package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"nordgen/internal/constants"
	"nordgen/internal/models"
	"nordgen/internal/textutil"
)

type generateOptions struct {
	token    string
	prefs    models.UserPreferences
	provided map[string]bool
}

func parseGenerateOptions(args []string) (generateOptions, error) {
	options := generateOptions{
		prefs:    models.UserPreferences{DNS: defaultDNS, Keepalive: 25},
		provided: make(map[string]bool),
	}
	if err := options.parse(args, false); err != nil {
		return generateOptions{}, err
	}
	groups, err := normalizeGroups(options.prefs.Groups)
	if err != nil {
		return generateOptions{}, err
	}
	options.prefs.Groups = groups
	options.prefs.DNS = textutil.TrimSpace(options.prefs.DNS)
	if err := validateGroupConflict(options.prefs); err != nil {
		return generateOptions{}, err
	}
	if len(options.provided) != 0 {
		if err := options.prefs.Validate(); err != nil {
			return generateOptions{}, err
		}
	}
	return options, nil
}

func parseGetKeyOptions(args []string) (string, error) {
	var options generateOptions
	if err := options.parse(args, true); err != nil {
		return "", err
	}
	return options.token, nil
}

func isValue(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' || strings.Contains(arg, " ") {
		return true
	}
	first, _ := utf8.DecodeRuneInString(strings.TrimPrefix(arg[1:], "."))
	return unicode.IsDigit(first)
}

func (o *generateOptions) parse(args []string, keyOnly bool) error {
	var unknown []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			unknown = append(unknown, arg)
			unknown = append(unknown, args...)
			break
		}
		if !keyOnly && len(arg) > 2 && arg[0] == '-' && arg[1] != '-' {
			arg = o.splitOption(arg)
		}
		name, value, attached := strings.Cut(arg, "=")
		if len(name) > 2 && name[0] == '-' && name[1] != '-' {
			name, value, attached = arg[:2], arg[2:], true
		}
		option, label := identifyOption(name, keyOnly)
		if label == "" {
			unknown = append(unknown, arg)
			continue
		}
		switch option {
		case 'i', 'e':
			if attached {
				return fmt.Errorf("argument %s: ignored explicit argument '%s'", label, value)
			}
			o.setSwitch(option)
			continue
		}
		if !attached {
			if len(args) == 0 || !isValue(args[0]) {
				if option == 'g' {
					return fmt.Errorf("argument %s: expected at least one argument", label)
				}
				return fmt.Errorf("argument %s: expected one argument", label)
			}
			value = args[0]
			args = args[1:]
		}
		switch option {
		case 't':
			o.token = value
			if !keyOnly {
				o.provided["token"] = true
			}
		case 'd':
			o.prefs.DNS = value
			o.provided["dns"] = true
		case 'g':
			o.prefs.Groups = append(o.prefs.Groups, value)
			for !attached && len(args) > 0 && isValue(args[0]) {
				o.prefs.Groups = append(o.prefs.Groups, args[0])
				args = args[1:]
			}
			o.provided["group"] = true
		case 'k':
			parsed, ok := textutil.ParseDecimal(value)
			if !ok {
				return fmt.Errorf("argument %s: invalid int value: '%s'", label, value)
			}
			o.prefs.Keepalive = parsed
			o.provided["keepalive"] = true
		}
	}
	if len(unknown) != 0 {
		return fmt.Errorf("unrecognized arguments: %s", strings.Join(unknown, " "))
	}
	return nil
}

func (o *generateOptions) splitOption(arg string) string {
	rest := arg[1:]
	for len(rest) > 1 && (rest[0] == 'i' || rest[0] == 'e') && rest[1] != '=' && rest[1] != '-' {
		o.setSwitch(rest[0])
		rest = rest[1:]
	}
	if len(rest) == len(arg)-1 {
		return arg
	}
	return "-" + rest
}

func identifyOption(name string, keyOnly bool) (byte, string) {
	if name == "-t" || name == "--token" {
		return 't', "-t/--token"
	}
	if keyOnly {
		return 0, ""
	}
	switch name {
	case "-i", "--ip":
		return 'i', "-i/--ip"
	case "-e", "--exclude-dedicated":
		return 'e', "-e/--exclude-dedicated"
	case "-d", "--dns":
		return 'd', "-d/--dns"
	case "-g", "--group":
		return 'g', "-g/--group"
	case "-k", "--keepalive":
		return 'k', "-k/--keepalive"
	}
	return 0, ""
}

func (o *generateOptions) setSwitch(name byte) {
	if name == 'i' {
		o.prefs.UseIP = true
		o.provided["use_ip"] = true
	} else {
		o.prefs.ExcludeDedicated = true
		o.provided["exclude_dedicated"] = true
	}
}

func normalizeGroups(values []string) ([]string, error) {
	groups := values[:0]
	for _, value := range values {
		alias := textutil.TrimSpace(value)
		groupID, exists := constants.GroupID(strings.ToLower(alias))
		if !exists || utf8.RuneCountInString(alias) != len(alias) {
			return nil, fmt.Errorf("unknown server group %q", value)
		}
		if slices.Contains(groups, groupID) {
			continue
		}
		groups = append(groups, groupID)
	}
	return groups, nil
}

func validateGroupConflict(preferences models.UserPreferences) error {
	if preferences.ExcludeDedicated && slices.Contains(preferences.Groups, constants.GroupDedicatedID) {
		return errors.New("cannot require the dedicated group while excluding dedicated servers")
	}
	return nil
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

var errInvalidToken = errors.New("token must contain exactly 64 hexadecimal characters")

func validateToken(value string) (string, error) {
	token := textutil.TrimSpace(value)
	if len(token) != 64 {
		return "", errInvalidToken
	}
	for i := range len(token) {
		if !isHex(token[i]) {
			return "", errInvalidToken
		}
	}
	return token, nil
}

func redactTokens(message string) string {
	var result strings.Builder
	start, digits := 0, 0
	for i := range len(message) {
		if !isHex(message[i]) {
			digits = 0
			continue
		}
		digits++
		if digits == 64 {
			result.WriteString(message[start : i+1-digits])
			result.WriteString("[redacted]")
			digits = 0
			start = i + 1
		}
	}
	if start == 0 {
		return message
	}
	result.WriteString(message[start:])
	return result.String()
}
