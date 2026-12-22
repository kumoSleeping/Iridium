# 报错登记

每种出错原因在 `internal/fault/kinds.go` 登记一次，别处只引用。没登记的用不了，登记了没有文案的编译不过。

## 一条登记

```go
PeerOld = register(Kind{Code: "peer_old", Status: 409, Means: "the other Iridium is too old for this"})
```

| 字段 | 类型 | 说明 |
|---|---|---|
| `Code` | string | 原因码，全库唯一，重复即启动失败 |
| `Status` | int | HTTP 状态码；个别接口要别的用 `k.At(状态码)` |
| `Means` | string | 一句英文说明，进生成的类型 |
| `Told` | bool | 消息本身已说清（哪个字段、谁能批准），网页照原文显示；其余用网页文案 `code.<码>` |
| `Broad` | bool | 只说没做成的大类（`offline`、`not_live`、`bad_request`）；同一个错误里有更细的，用更细的 |

回答：`409 {"code": "peer_old", "message": "…"}`。

## 用法

- 错误在产生处带上原因：`fault.New(k, 文本)`，属于某个旧错误的用 `fault.Under(旧错误, k, 文本)`，有类型的错误加方法 `Fault()`。
- 回答用 `refuse(w, k, 消息)`，只收登记项，不收字符串和状态码；或 `s.error(w, r, err)`，由 `fault.Of(err)` 取原因。没登记的错误回 500 `internal` 并记日志。
- 两个 Iridium 之间随错误带原因码（`sessions.Err.Fault`）；旧版没有这个字段，按原来的大类。
- 网页用 `web/src/faults.ts`：`faultOf(e)` 取码，`errText(e)` 取文案。

## 节点没答

只由 `Server.nodeDown(app)` 判断，依次是：

| 码 | 情形 |
|---|---|
| `node_updating` | 对方更新重启中 |
| `peer_old`、`here_old` | 对方、这边版本过旧 |
| `node_sessions_down` | Link 连着，会话通道断开 |
| `node_offline` | Link 断开 |
| `node_unanswered` | 已发出，断开前没有回答，可能已执行 |

应用列表的 `App.why` 是同一个码（`far` 为假时）。电脑没连着是 `offline`。

## 新增原因

1. 在 `kinds.go` 登记，运行 `go generate ./internal/fault`。
2. 在 `web/src/i18n/zh.ts`、`en.ts` 写 `code.<码>`（`Told` 的不写）。

## 检查

- 编译：`refuse` 只收 `*fault.Kind`；网页缺文案 `tsc` 失败。
- `internal/fault/fault_test.go`：扫描全库的包级错误，没登记的要写明 `// internal: 理由`；生成的文件要是最新的。
- `web/test/faults.test.ts`：没有多余的文案；网页不按状态码猜原因。
