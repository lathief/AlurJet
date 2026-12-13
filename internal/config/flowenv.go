package config

import (
	"fmt"
	"os"
	"strings"
)

// LookupFlowVar resolves an ALURJET_FLOW_* variable from environment or its <VAR>_FILE counterpart.
func LookupFlowVar(name string) (string, bool, error) {
	return lookupFlowVarFrom(os.LookupEnv, os.ReadFile, name)
}

func lookupFlowVarFrom(lookup lookupEnvFunc, readFile readFileFunc, name string) (string, bool, error) {
	val, hasVal := lookup(name)
	filePath, hasFile := lookup(name + "_FILE")

	valSet := hasVal && strings.TrimSpace(val) != ""
	fileSet := hasFile && strings.TrimSpace(filePath) != ""

	if valSet && fileSet {
		return "", false, fmt.Errorf("cannot set both %s and %s_FILE", name, name)
	}
	if fileSet {
		b, err := readFile(strings.TrimSpace(filePath))
		if err != nil {
			return "", false, fmt.Errorf("failed to read %s_FILE", name)
		}
		trimmed := strings.TrimSpace(string(b))
		if trimmed == "" {
			return "", false, nil
		}
		return trimmed, true, nil
	}
	if !valSet {
		return "", false, nil
	}
	return strings.TrimSpace(val), true, nil
}
