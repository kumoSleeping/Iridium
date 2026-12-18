// Package apppair is ir pair: an app (a Bot, a script) asks an Iridium for its TOKEN by pairing
// (POST /v1/internal/pair), a person there allows it, and the TOKEN goes into a file, never printed.
package apppair

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/iraddr"
)

// PairUsage is ir pair's help.
const PairUsage = `ir pair [<地址>] --name <名字> (--into <文件> | --env <文件>:<变量>) [--login <ID>] [--type <类型>] [--program <程序>]
  替一个程序向 Iridium 申请接入：打印配对码，对方核对后允许，TOKEN 写进文件（0600），不打印。
  之后程序带 Authorization: Bearer <TOKEN> 访问，以打印出的登录 ID 说话（Satori-User-ID，也在 READY 的 logins 里）。
  不给地址：本机的 Iridium（经 socket）。配对一直开着；待批的太多时一直等。
  --into   文件里只有 TOKEN
  --env    在 .env 文件里写入或替换一行 <变量>=<TOKEN>，如 --env .env:IR_TOKEN
  --login  随应用一并批准的登录的名字，默认同 --name；ID 由 Iridium 分配；--login= 不带登录
  --type   显示用的类型，如 bot、script
`

// PairMain runs ir pair with args (after "pair"): an app's TOKEN by pairing (POST /v1/internal/pair), into
// a file; never printed, so an agent that runs it does not see it. No address: this host's Iridium,
// through its socket.
func PairMain(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	name := fs.String("name", "", "")
	into := fs.String("into", "", "")
	envTo := fs.String("env", "", "")
	login := fs.String("login", "", "")
	program := fs.String("program", "", "")
	typ := fs.String("type", "", "")
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stdout, PairUsage)
				return 0
			}
			fmt.Fprintf(stderr, "ir pair: %v\n\n%s", err, PairUsage)
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
	// No --login: the login is called as the app is; --login= alone: none.
	loginSet := false
	fs.Visit(func(f *flag.Flag) { loginSet = loginSet || f.Name == "login" })
	if !loginSet {
		*login = *name
	}
	if len(pos) > 1 || *name == "" || (*into == "") == (*envTo == "") {
		fmt.Fprint(stderr, PairUsage)
		return 2
	}
	var path, envName string
	var err error
	if *into != "" {
		path, err = filepath.Abs(*into)
	} else {
		i := strings.LastIndexByte(*envTo, ':')
		if i <= 0 || !envVar((*envTo)[i+1:]) {
			fmt.Fprintf(stderr, "ir pair: --env <文件>:<变量>, as .env:IR_TOKEN\n")
			return 2
		}
		envName = (*envTo)[i+1:]
		path, err = filepath.Abs((*envTo)[:i])
	}
	if err != nil {
		fmt.Fprintf(stderr, "ir pair: %v\n", err)
		return 2
	}
	o := pairer{Name: *name, Type: *typ, Program: *program, Login: *login, Out: stdout}
	endpoint := ""
	if len(pos) == 1 {
		if o.URL, err = iraddr.Address(pos[0]); err != nil {
			fmt.Fprintf(stderr, "ir pair: %v\n", err)
			return 2
		}
		endpoint = o.URL
	} else {
		// The host's Iridium, through its socket; the app then speaks to its address.
		cfg := hostConfig()
		sock := cmp.Or(os.Getenv("IRIDIUM_SOCKET"), cfg.SocketPath())
		o.URL, o.Where, endpoint = "http://ir", "本机", "http://"+cfg.Listen
		o.HTTP = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tok, err := o.pair(ctx)
	if errors.Is(err, ErrNameTaken) {
		fmt.Fprintf(stderr, "ir pair: 名字 %s 已被占用：换一个（--name）\n", *name)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "ir pair: %v\n", err)
		return 1
	}
	if envName != "" {
		err = setEnvLine(path, envName, tok)
	} else if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = os.WriteFile(path, []byte(tok+"\n"), 0o600)
	}
	if err != nil {
		fmt.Fprintf(stderr, "ir pair: %v\n", err)
		return 1
	}
	where := path
	if envName != "" {
		where = path + " 的 " + envName
	}
	fmt.Fprintf(stdout, "已接入。地址 %s，TOKEN 在 %s", endpoint, where)
	if o.Login != "" {
		fmt.Fprintf(stdout, "，登录 %s", o.Login)
	}
	fmt.Fprintln(stdout)
	return 0
}

// hostConfig is this host's Iridium's config, as ir reads it (IRIDIUM_CONFIG, else the default).
func hostConfig() config.Config {
	cfg, err := config.Load(cmp.Or(os.Getenv("IRIDIUM_CONFIG"), config.DefaultPath()))
	if err != nil {
		cfg = config.Default()
	}
	return cfg
}

// envVar: name may be an environment variable's.
func envVar(name string) bool {
	for i, r := range name {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return name != ""
}

// setEnvLine puts name=value into the .env file at path: the line for name replaced, else added;
// the file kept 0600, as it holds a TOKEN.
func setEnvLine(path, name, value string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	line := name + "=" + value
	var lines []string
	set := false
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if k, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "export "), "="); ok && strings.TrimSpace(k) == name {
			if !set {
				lines, set = append(lines, line), true
			}
			continue
		}
		if l != "" || len(lines) > 0 {
			lines = append(lines, l)
		}
	}
	if !set {
		lines = append(lines, line)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// pairer is one app's pairing at an Iridium.
type pairer struct {
	URL     string // the Iridium: https://host[:port]
	Name    string
	Type    string
	Program string
	Login   string       // the login it speaks as, approved with it; "": none
	Where   string       // the Iridium as a person reads it; "": URL
	HTTP    *http.Client // nil: a client with timeouts
	Out     io.Writer    // what a person reads
}

var (
	ErrNameTaken = errors.New("名字已被占用")
	ErrBadName   = errors.New("名字不能用")
	ErrDenied    = errors.New("配对被拒绝")
)

var pairWait, pairPoll, pairFullWait = 30 * time.Second, 2 * time.Second, 5 * time.Second

func (o *pairer) say(format string, a ...any) {
	if o.Out != nil {
		fmt.Fprintf(o.Out, format+"\n", a...)
	}
}

func (o *pairer) where() string { return cmp.Or(o.Where, o.URL) }

// pair asks the Iridium to pair until a person allows it (the TOKEN) or declines it. While it
// takes no more requests (too many waiting) it asks again.
func (o *pairer) pair(ctx context.Context) (string, error) {
	who := api.PairRequest{Name: o.Name, Type: o.Type, Program: o.Program}
	if o.Login != "" {
		// What it asks is the login's name; its ID is Iridium's, given back as it is allowed.
		who.Login = &api.PairLogin{ID: o.Login, Name: o.Login}
	}
	const path = "/v1/internal/pair"
	full := false
	for {
		var p api.Pairing
		code, refusal, err := o.call(ctx, http.MethodPost, path, who, &p)
		if err == nil && code == http.StatusForbidden && refusal.Code == "too_many_pending" {
			if !full {
				o.say("%s 待批的配对太多：等待中", o.where())
				full = true
			}
			if !sleep(ctx, pairFullWait) {
				return "", ctx.Err()
			}
			continue
		}
		full = false
		if err == nil && code == http.StatusConflict && refusal.Code == "name_taken" {
			return "", ErrNameTaken
		}
		if err == nil && code == http.StatusUnprocessableEntity && refusal.Code == "bad_name" {
			return "", fmt.Errorf("%w（%s）", ErrBadName, refusal.NameError)
		}
		if err == nil && code != http.StatusOK {
			err = fmt.Errorf("HTTP %d %s", code, refusal.Message)
		} else if err == nil && (p.Request == "" || p.Code == "") {
			err = errors.New("no code in the answer")
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			o.say("无法配对 %s：%v，%d 秒后重试", o.where(), err, int(pairWait/time.Second))
			if !sleep(ctx, pairWait) {
				return "", ctx.Err()
			}
			continue
		}
		o.say("配对码 %s：在 %s 的网页上核对后允许", p.Code, o.where())
	poll:
		for {
			if !sleep(ctx, pairPoll) {
				return "", ctx.Err()
			}
			var st api.PairState
			code, _, err := o.call(ctx, http.MethodGet, path+"/"+url.PathEscape(p.Request), nil, &st)
			switch {
			case err != nil || (code != http.StatusOK && code != http.StatusUnprocessableEntity):
				continue // as pending
			case code == http.StatusUnprocessableEntity || st.Status == "expired":
				o.say("配对码已过期，重新申请")
				break poll
			case st.Status == "allowed" && st.Token != "":
				if st.Login != "" {
					o.Login = st.Login
				}
				return st.Token, nil
			case st.Status == "denied":
				return "", ErrDenied
			}
		}
	}
}

// call sends a JSON request to the Iridium: the status, the refusal if not 200, and the body read
// into out.
func (o *pairer) call(ctx context.Context, method, path string, body, out any) (int, api.Error, error) {
	var refusal api.Error
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, refusal, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, o.URL+path, r)
	if err != nil {
		return 0, refusal, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, refusal, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, refusal, err
		}
	}
	if resp.StatusCode != http.StatusOK {
		_ = json.Unmarshal(raw, &refusal)
	}
	return resp.StatusCode, refusal, nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
