//go:build js && wasm

package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/jacqueskang/ashline/cli/internal/calc"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

var cachedPack *intel.Pack

func main() {
	api := js.Global().Get("Object").New()
	api.Set("loadPack", js.FuncOf(loadPack))
	api.Set("evaluate", js.FuncOf(evaluate))
	js.Global().Set("ashlineWasm", api)
	select {}
}

func loadPack(_ js.Value, args []js.Value) any {
	if len(args) == 0 {
		return map[string]any{"ok": false, "error": "pack JSON is required"}
	}
	pack, err := intel.Parse([]byte(args[0].String()))
	if err != nil {
		cachedPack = nil
		return map[string]any{"ok": false, "error": err.Error()}
	}
	cachedPack = pack
	return map[string]any{"ok": true}
}

func evaluate(_ js.Value, args []js.Value) any {
	if cachedPack == nil {
		return errorJSON("model pack has not been loaded")
	}
	if len(args) == 0 {
		return errorJSON("request JSON is required")
	}
	var req calc.Request
	if err := json.Unmarshal([]byte(args[0].String()), &req); err != nil {
		return errorJSON(err.Error())
	}
	response, err := calc.Evaluate(cachedPack, req)
	if err != nil {
		return errorJSON(err.Error())
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		return errorJSON(err.Error())
	}
	return string(encoded)
}

func errorJSON(message string) string {
	encoded, _ := json.Marshal(map[string]string{"error": message})
	return string(encoded)
}
