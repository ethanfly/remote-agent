package store

import (
	"encoding/json"
	"testing"
)

func TestProjectDirectory(t *testing.T) {
	d := &Device{OS: "windows", AllowedRoots: []string{`C:\work`}}
	p := &Project{Name: "demo", Root: `c:\work\demo`}
	for tool, input := range map[string]string{"shell.exec": `{"cwd":"D:/","command":"pwd"}`, "search.glob": `{}`, "fs.read": `{"path":"file"}`} {
		raw, err := p.ToolArgs(d, tool, []byte(input))
		var args map[string]string
		if err != nil || json.Unmarshal(raw, &args) != nil {
			t.Fatal(err)
		}
		if tool == "shell.exec" && args["cwd"] != p.Root || tool == "fs.read" && args["path"] != "c:/work/demo/file" || tool == "search.glob" && args["path"] != "c:/work/demo" {
			t.Fatal(args)
		}
	}
	for _, root := range []string{"C:/worker", "C:/work/../private", "D:/work", "relative"} {
		p.Root = root
		if p.Valid(d) {
			t.Fatal(root)
		}
	}
	d.OS = "linux"
	d.AllowedRoots = []string{"/work"}
	p.Root = "/work/demo"
	if !p.Valid(d) {
		t.Fatal(p)
	}
	d.AllowedRoots = nil
	if _, err := p.ToolArgs(d, "shell.exec", []byte("{}")); err == nil {
		t.Fatal("revoked")
	}
}
