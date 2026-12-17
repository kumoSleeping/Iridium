package codemode

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/dop251/goja"

	"github.com/kumoSleeping/iridium/internal/passthrough"
)

func help(topic string) string {
	const commands = "ir.bash(cmd, opts?), ir.sh(place, cmd, opts?) -> {code,stdout,stderr}. place is host@<node> (Link host), <name>@<node> (Lite Bash), or /@ir/<place>/<dir>. opts.stdin is literal text. For Windows use opts.with='ps' or 'cmd'."
	const files = "ir.read(path, {offset,limit}?) -> text or image handle. ir.edit(path,old,new,replaceAll?), ir.write(path,content). Edit local files directly, even after shell writes. Read existing remote files (/@ir/host@<node>/path or /@ir/<name>@<node>/path) first."
	const cu = "ir.cu(host, script, {session,no_zones,force}?) or ir.cu(host, {goal,accept,stop,window?,inputs?,max_steps?,engine?}) -> {text,image,localPath}. Targets the local host (\"\") or host@<linked node> (Lite Bash connections unsupported). Direct mode runs cu scripts; proxy mode delegates multi-step UI tasks to the configured low-cost proxy model (ir help icu proxy). localPath is temporary."
	const images = "image(pathOrHandle) emits a picture (up to four). Handles expose .width, .height, .mimeType (also via ir.img.info(img)). ir.img.crop(img,x,y,w,h) (must stay within bounds), ir.img.resize(img,w,h) (pass 0 on one side to keep aspect ratio), ir.img.diff(a,b) (same size) return handles."
	const extra = "ir.api(method,path,body?) -> JSON from the session's ir api (e.g. ir.api('GET','internal/apps') or ir.api('POST','message.list',{channel_id})). text(value), console.log/info/warn/error(...), store(key,json), load(key), exit()."
	switch strings.TrimPrefix(topic, "ir.") {
	case "bash", "sh":
		return commands
	case "read", "edit", "write":
		return files
	case "cu":
		return cu
	case "img", "image":
		return images
	case "api", "store", "load":
		return extra
	default:
		return strings.Join([]string{commands, files, cu, images, extra}, "\n")
	}
}

func (p *program) options(v goja.Value, out any) {
	if v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		p.check(json.Unmarshal(p.json(v), out))
	}
}

func (p *program) file(req passthrough.Request) passthrough.Result {
	p.check(p.ctx.Err())
	result, err := p.host.File(req)
	p.check(err)
	return result
}

func (p *program) read(path string, opts goja.Value) goja.Value {
	var o struct{ Offset, Limit int }
	p.options(opts, &o)
	r := p.file(passthrough.Request{Op: "read", Path: path, Offset: o.Offset, Limit: o.Limit})
	if r.Image != "" {
		return p.picture(r)
	}
	return p.vm.ToValue(r.Text)
}

func (p *program) edit(path, old string, replacement goja.Value, all bool) string {
	s := p.stringArg(replacement)
	return p.file(passthrough.Request{Op: "edit", Path: path, Old: old, New: &s, All: all}).Text
}

func (p *program) write(path string, content goja.Value) string {
	s := p.stringArg(content)
	return p.file(passthrough.Request{Op: "write", Path: path, Text: &s}).Text
}

func (p *program) stringArg(v goja.Value) string {
	if _, ok := v.(goja.String); !ok {
		panic(p.vm.NewTypeError("expected a string"))
	}
	return v.String()
}

func (p *program) cu(computer string, scriptOrProxy, opts goja.Value) *goja.Object {
	req := passthrough.Request{Op: passthrough.ToolICU, Computer: computer}
	if _, ok := scriptOrProxy.(goja.String); ok {
		var o struct {
			Session string
			NoZones bool `json:"no_zones"`
			Force   bool
		}
		p.options(opts, &o)
		req.Script = scriptOrProxy.String()
		req.Session = o.Session
		req.NoZones = o.NoZones
		req.Force = o.Force
	} else if obj, ok := scriptOrProxy.(*goja.Object); ok && obj != nil && obj.ClassName() != "Array" {
		var o struct {
			Window      string            `json:"window"`
			Goal        string            `json:"goal"`
			Accept      string            `json:"accept"`
			Stop        string            `json:"stop"`
			Inputs      map[string]string `json:"inputs"`
			MaxSteps    int               `json:"max_steps"`
			MaxStepsAlt int               `json:"maxSteps"`
			Engine      string            `json:"engine"`
		}
		p.options(scriptOrProxy, &o)
		if strings.TrimSpace(o.Goal) == "" {
			panic(p.vm.NewTypeError("ir.cu proxy options require goal"))
		}
		maxSteps := o.MaxSteps
		if maxSteps == 0 {
			maxSteps = o.MaxStepsAlt
		}
		req.Window = o.Window
		req.Goal = o.Goal
		req.Accept = o.Accept
		req.Stop = o.Stop
		req.Inputs = o.Inputs
		req.MaxSteps = maxSteps
		req.Engine = o.Engine
	} else {
		panic(p.vm.NewTypeError("ir.cu expects a script string or proxy options {goal, accept, stop}"))
	}
	r := p.file(req)
	out := p.vm.NewObject()
	out.Set("text", r.Text)
	if r.Image != "" {
		handle := p.picture(r)
		out.Set("image", handle)
		img := p.images[handle]
		var path string
		get := p.vm.ToValue(func() string {
			if path == "" {
				path = p.tempImage(img)
			}
			return path
		})
		p.check(out.DefineAccessorProperty("localPath", get, nil, goja.FLAG_FALSE, goja.FLAG_FALSE))
	}
	return out
}

func (p *program) bash(cmd, opts goja.Value) Output {
	return p.command("", cmd, opts)
}

func (p *program) sh(place string, cmd, opts goja.Value) Output {
	if strings.TrimSpace(place) == "" {
		panic(p.vm.NewTypeError("ir.sh requires a computer"))
	}
	return p.command(place, cmd, opts)
}

func (p *program) command(place string, cmd, opts goja.Value) Output {
	var o struct {
		Stdin *string
		With  string
	}
	p.options(opts, &o)
	c := Command{Stdin: o.Stdin, With: o.With}
	if _, ok := cmd.(goja.String); ok {
		c.Line = cmd.String()
	} else if obj, ok := cmd.(*goja.Object); ok && obj.ClassName() == "Array" {
		n := obj.Get("length").ToInteger()
		if n < 1 || n > 65536 {
			panic(p.vm.NewTypeError("expected a nonempty argument list"))
		}
		for i := range int(n) {
			c.Args = append(c.Args, p.stringArg(obj.Get(strconv.Itoa(i))))
		}
	}
	if strings.TrimSpace(c.Line) == "" && (len(c.Args) == 0 || c.Args[0] == "") {
		panic(p.vm.NewTypeError("expected a command"))
	}
	p.check(p.ctx.Err())
	result, err := p.host.Shell(place, c)
	p.check(err)
	return result
}

func (p *program) api(method, path string, body goja.Value) any {
	var raw json.RawMessage
	if body != nil && !goja.IsUndefined(body) {
		raw = p.json(body)
	}
	p.check(p.ctx.Err())
	result, err := p.host.API(method, path, raw)
	p.check(err)
	return result
}
