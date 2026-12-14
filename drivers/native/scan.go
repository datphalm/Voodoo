package main

import (
	"math"
	"strconv"
	"strings"

	vdp "voodoo/sdk/vdp/go"
)

// Keep replay declarative. The only varying input is an int32 score. The
// fixture independently checks the signature against its live object graph.
const scoreSignature = "56 44 50 31 ?? ?? ?? ?? 53 43 4F 52"

const recipePrefix = `[mod]
id = "native-score"
name = "Native fixture score"
version = "1.0.0"
schema = 3
targets = ["local"]
capabilities = ["vdp"]

[drivers.native]
transport = "stdio"
command = "voodoo-driver-native.exe"

[rules.score]
trigger = "apply"
action = "vdp.invoke"
args = '{"driver":"native","node":"fixture","name":"recipe.apply","args":{"pattern":"` + scoreSignature + `","score":`
const recipeSuffix = "}}'\n"

func exportRecipe(pattern string, score int) (string, error) {
	if pattern != scoreSignature || score < math.MinInt32 || score > math.MaxInt32 {
		return "", vdp.Invalid
	}
	return recipePrefix + strconv.Itoa(score) + recipeSuffix, nil
}

// Accept only the exported schema-3 document. In particular, never execute
// a command or arbitrary action taken from an imported mod.toml file.
func parseRecipe(toml string) (pattern string, score int, err error) {
	if len(toml) > 1024 {
		return "", 0, vdp.Invalid
	}
	value, ok := strings.CutPrefix(strings.ReplaceAll(toml, "\r\n", "\n"), recipePrefix)
	if !ok {
		return "", 0, vdp.Invalid
	}
	value, ok = strings.CutSuffix(value, recipeSuffix)
	n, parseErr := strconv.ParseInt(value, 10, 32)
	if !ok || parseErr != nil || strconv.FormatInt(n, 10) != value {
		return "", 0, vdp.Invalid
	}
	return scoreSignature, int(n), nil
}
