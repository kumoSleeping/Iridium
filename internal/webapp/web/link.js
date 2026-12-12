const form = document.querySelector("form");
const statusLine = document.querySelector("#status");
const code = new URL(location.href).searchParams.get("code");
const endpoint = "/v1/internal/link/confirm";
const groups = document.querySelector("#groups");
const agents = document.querySelector("#agents");
const all = form.elements.namedItem("all");
const send = form.querySelector("button");
function option(parent, name, value, text, checked) {
  const label = document.createElement("label");
  const checkbox = document.createElement("input");
  checkbox.type = "checkbox";
  checkbox.name = name;
  checkbox.value = String(value);
  checkbox.checked = checked;
  label.append(checkbox, text);
  parent.append(label);
}
async function load() {
  if (!code) throw new Error("缺少确认码");
  const res = await fetch(endpoint + "?code=" + encodeURIComponent(code), { cache: "no-store" });
  if (!res.ok) throw new Error(res.status === 403 ? "请先登录" : "确认地址无效或已过期");
  const request = await res.json();
  document.querySelector("#by").textContent = request.name + " · " + (request.by.name || request.by.id);
  document.querySelector("#account").textContent = "Master · " + request.login;
  const edit = request.back && request.admin;
  if (edit) {
    form.querySelector("fieldset").hidden = false;
    all.checked = !!request.back.all;
    all.onchange = () => { groups.hidden = all.checked || !request.groups?.length; };
    all.onchange();
    agents.hidden = !request.agents?.length;
    for (const group of request.groups || []) option(groups, "groups", group.id, group.name, request.back.groups?.includes(group.id));
    for (const agent of request.agents || []) option(agents, "agents", agent, agent, request.back.offered?.some((x) => x.agent === agent));
  } else if (request.back) statusLine.textContent = "回程待管理员批准";
  form.hidden = false;
  form.onsubmit = async (event) => {
    event.preventDefault();
    if (send.disabled) return;
    send.disabled = true;
    const data = new FormData(form);
    const back = edit ? { all: all.checked, groups: all.checked ? [] : data.getAll("groups").map(Number), offered: data.getAll("agents").map((agent) => ({ agent })) } : undefined;
    try {
      const response = await fetch(endpoint, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ code, back }) });
      if (!response.ok) throw new Error(response.status === 422 ? "确认地址已失效" : "连接失败");
      form.hidden = true;
      statusLine.textContent = request.back && !edit ? "已连接，回程待批准" : "已确认";
      history.replaceState(null, "", location.pathname);
    } catch (error) {
      statusLine.textContent = error.message;
      send.disabled = false;
    }
  };
}
load().catch((error) => { statusLine.textContent = error.message; });
