package cli

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

// publicCmd is ir public (docs/public.md "命令行"):
//
//	ir public                          the state; nothing set, at a terminal: asks how
//	ir public listen <local|all>       listen on 127.0.0.1 or 0.0.0.0, its port kept, at once
//	ir public url <address>            the public address (http:// or https://)
//	ir public cloudflare [--host <h>]  a Cloudflare tunnel, its address set
//	ir public off                      no address (and the tunnel removed); listen as it is
//
// Whether others log in follows from listen and the address (api.PublicState.Gated). Looking is
// anyone's; changing it the host's Master or a Member, or an agent in a turn of theirs (the
// daemon decides); choosing how, without arguments, at a terminal.
func publicCmd(e adminEnv, args []string, stdout, stderr io.Writer) int {
	var flowReq *api.StartPublic
	var setReq *api.SetPublic
	off := false
	address := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw != "" && !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		return raw
	}
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "off":
		off = true
	case args[0] == "listen" && len(args) == 2 && (args[1] == "local" || args[1] == "all" || args[1] == "127.0.0.1" || args[1] == "0.0.0.0"):
		all := args[1] == "all" || args[1] == "0.0.0.0"
		setReq = &api.SetPublic{ListenAll: &all}
	case len(args) == 2 && (args[0] == "--host" || args[0] == "-host"): // iridium install -public
		flowReq = &api.StartPublic{Method: "cloudflare", Host: args[1]}
	case args[0] == "cloudflare" && len(args) == 1:
		flowReq = &api.StartPublic{Method: "cloudflare"}
	case args[0] == "cloudflare" && len(args) == 3 && (args[1] == "--host" || args[1] == "-host"):
		flowReq = &api.StartPublic{Method: "cloudflare", Host: args[2]}
	case args[0] == "url" && len(args) == 2:
		setReq = &api.SetPublic{Origin: address(args[1])}
	default:
		fmt.Fprintln(stderr, "用法：ir public | ir public listen <local|all> | ir public url <地址> | ir public cloudflare [--host <地址>] | ir public off")
		return 2
	}
	var st api.PublicState
	if _, err := e.call("GET", "/v1/internal/public", nil, &st); err != nil {
		return failed(stderr, "public", err)
	}
	person := e.tty && !e.agent
	if len(args) == 0 && st.Gated {
		printPublic(stdout, st)
		// This machine's browser: a link of its own, once, for a while (docs/public.md "本机窗口").
		var lw api.LocalWindow
		if !e.agent {
			if _, err := e.call("POST", "/v1/internal/public/local", nil, &lw); err == nil {
				fmt.Fprintf(stdout, "本机      %s（%s 前有效，用一次）\n", lw.Link, time.UnixMilli(lw.Expires).Format("15:04"))
			}
		}
		return 0
	}
	if len(args) == 0 && !person {
		printPublic(stderr, st)
		fmt.Fprintln(stderr, "选方式要在终端里跑 ir public；或直接 ir public listen all | url <地址> | cloudflare。")
		return 2
	}
	in := bufio.NewReader(e.stdin)
	switch {
	case off:
		if _, err := e.call("DELETE", "/v1/internal/public", nil, nil); err != nil {
			// A daemon with no Cloudflare flow (tests): the address alone.
			if _, err2 := e.call("PUT", "/v1/internal/public", api.SetPublic{}, nil); err2 != nil {
				return failed(stderr, "public", err)
			}
		}
		var next api.PublicState
		if _, err := e.call("GET", "/v1/internal/public", nil, &next); err == nil {
			printPublic(stdout, next)
		}
		return 0
	case setReq != nil:
		var next api.PublicState
		if _, err := e.call("PUT", "/v1/internal/public", setReq, &next); err != nil {
			return failed(stderr, "public", err)
		}
		printPublic(stdout, next)
		return 0
	case flowReq != nil:
		if _, err := e.call("POST", "/v1/internal/public/flow", flowReq, nil); err != nil {
			return failed(stderr, "public", err)
		}
	case st.Flow.Running:
	case st.Flow.Method != "":
		// Begun before and stopped: on from there.
		if _, err := e.call("POST", "/v1/internal/public/flow/retry", nil, nil); err != nil {
			return failed(stderr, "public", err)
		}
	default:
		fmt.Fprint(stdout, "方式\n  1  Cloudflare 隧道  Cloudflare 上的域名，监听不变\n  2  公网地址         已经转到本机的地址（反代、frp、Tailscale）\n  3  监听 0.0.0.0     局域网、公网 IP 直连\n选择 [1]: ")
		var req *api.SetPublic
		switch line(in) {
		case "2":
			fmt.Fprintf(stdout, "本机      %s\n地址: ", st.Flow.Local)
			req = &api.SetPublic{Origin: address(line(in))}
		case "3":
			all := true
			req = &api.SetPublic{ListenAll: &all}
		default:
			if _, err := e.call("POST", "/v1/internal/public/flow", api.StartPublic{Method: "cloudflare"}, nil); err != nil {
				return failed(stderr, "public", err)
			}
		}
		if req != nil {
			var next api.PublicState
			if _, err := e.call("PUT", "/v1/internal/public", req, &next); err != nil {
				return failed(stderr, "public", err)
			}
			printPublic(stdout, next)
			return 0
		}
	}
	return e.followPublic(in, stdout, stderr)
}

func line(in *bufio.Reader) string {
	s, _ := in.ReadString('\n')
	return strings.TrimSpace(s)
}

var stepName = map[string]string{"cloudflared": "cloudflared", "login": "授权", "host": "子域名", "tunnel": "隧道", "check": "外网检查"}

var noteWords = map[string]string{"running": "运行中", "checking": "检查中 %s 秒", "download_failed": "下载失败", "unauthorized": "未授权",
	"no_domain": "读不到域名", "dns_taken": "已有 DNS 记录", "bad_name": "只用字母、数字和 -", "error": "出错", "not_address": "不是地址",
	"not_https": "不是 HTTPS", "timeout": "超时", "unreachable": "不可达 %s", "not_this": "不是这台 Iridium", "not_outside": "无法区分外网请求", "forwarded_unmarked": "转发未标明来源"}

var noteCode = regexp.MustCompile(`^([a-z_]+)(?: (\d+))?$`)

// noteText is a step's note in words (the web page's noteText).
func noteText(n string) string {
	m := noteCode.FindStringSubmatch(n)
	if m == nil {
		return n
	}
	w, ok := noteWords[m[1]]
	if !ok {
		return n
	}
	if strings.Contains(w, "%s") {
		return fmt.Sprintf(w, m[2])
	}
	return w
}

// followPublic shows the steps as the daemon does them, a line each (the one at work rewritten
// in place), asks the subdomain when it is asked, and ends when the run does.
func (e adminEnv) followPublic(in *bufio.Reader, stdout, stderr io.Writer) int {
	shown := map[string]string{}
	link, live := "", "" // the link shown; the line being rewritten
	for {
		var st api.PublicState
		if _, err := e.call("GET", "/v1/internal/public", nil, &st); err != nil {
			return failed(stderr, "public", err)
		}
		f := st.Flow
		for _, s := range f.Steps {
			text := fmt.Sprintf("%-12s %s", stepName[s.Key], noteText(s.Note))
			switch s.State {
			case "run":
				if text != live {
					fmt.Fprintf(stdout, "\r\033[K… %s", text)
					live = text
				}
			case "done", "fail":
				if shown[s.Key] != s.State+text {
					mark := "✓"
					if s.State == "fail" {
						mark = "✗"
					}
					fmt.Fprintf(stdout, "\r\033[K%s %s\n", mark, text)
					shown[s.Key], live = s.State+text, ""
				}
			}
		}
		if f.Link != "" && f.Link != link {
			fmt.Fprintf(stdout, "\r\033[K  在浏览器里打开，登录 Cloudflare、选域名：\n  %s\n", f.Link)
			link, live = f.Link, ""
		}
		if f.Ask != "" {
			fmt.Fprintf(stdout, "\r\033[K子域名（.%s）[%s]: ", f.Domain, f.Ask)
			a := line(in)
			if a == "" {
				a = f.Ask
			}
			delete(shown, "host")
			if _, err := e.call("POST", "/v1/internal/public/flow/answer", api.PublicAnswer{Host: a}, nil); err != nil {
				return failed(stderr, "public", err)
			}
			live = ""
			continue
		}
		if !f.Running {
			if live != "" {
				fmt.Fprintln(stdout)
			}
			if f.Done && st.Origin != "" {
				fmt.Fprintf(stdout, "公网访问  %s\n邀请      ir invite\n", st.Origin)
				return 0
			}
			fmt.Fprintln(stderr, "停在出错的那一步；再跑 ir public 接着做。")
			return 1
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// printPublic says where the daemon listens, the address and the tunnel, and who gets in: this
// machine alone, or anyone with an issued link (ir invite).
func printPublic(w io.Writer, st api.PublicState) {
	if st.Listen != "" {
		fmt.Fprintf(w, "监听      %s\n", st.Listen)
	}
	if st.Origin != "" {
		fmt.Fprintf(w, "地址      %s\n", st.Origin)
	}
	if st.Method == "cloudflare" || st.Tunnel {
		ts := "已断开"
		if st.Tunnel {
			ts = "运行中"
		}
		fmt.Fprintf(w, "隧道      Cloudflare（%s）\n", ts)
	}
	if st.Gated {
		fmt.Fprintln(w, "登录      签发链接（ir invite）")
	} else {
		fmt.Fprintln(w, "登录      仅本机")
	}
}
