# 联网搜索配置

牛马的 `WebSearch` 和 `WebFetch` 由本机 Go 程序执行。搜索可以启用多个服务，前一个限流、超时或没有结果时自动换下一个；读取网页正文默认由本机直接打开，也可以交给选定的服务。

## 在桌面版配置

打开「设置 → 连接 → 联网搜索」：启用服务、填写 Key、调整使用顺序、选择正文读取方式，都在这一页完成。改动保存后，从下一次任务开始生效。

## 内置服务

| 标识 | 服务 | 密钥 | 能读正文 |
|---|---|---|---|
| `bing-cn` | 必应中国 | 没有 | 否 |
| `exa` | Exa | 可不填 | 是 |
| `anysearch` | AnySearch | 可不填 | 是 |
| `parallel` | Parallel | 可不填 | 是 |
| `keenable` | Keenable | 可不填 | 是 |
| `firecrawl` | Firecrawl | 可不填 | 是 |
| `tavily` | Tavily | 可不填 | 是 |
| `bocha` | 博查 | 必填 | 否 |
| `zhipu` | 智谱搜索 | 必填 | 否 |
| `searxng` | SearXNG（自己部署） | 没有，需填地址 | 否 |

「可不填」的服务官方提供免密钥访问，额度通常按 IP 计算，共用网络或代理时容易限流；填自己的 Key 后使用自己的额度。

## 配置文件

页面写入的是全局 `~/.niuma/settings.json` 的 `webSearch`，也可以手写，或在命令行用 `--settings` 临时传入。运行时默认不读取项目里的配置文件。

```json
{
  "webSearch": {
    "order": ["exa", "anysearch", "bing-cn"],
    "reader": "exa",
    "providers": {
      "exa": { "apiKey": "你的 Key" },
      "searxng": { "baseURL": "https://search.example.com" }
    }
  }
}
```

- `order`：启用的服务，按先后尝试。缺 Key 或缺地址的会跳过；为空时使用必应中国。
- `reader`：读取正文的服务；为空时由本机直接打开网页。
- `providers`：各服务的 Key 和地址。不要把带 Key 的配置提交到 Git。

搜索入口的优先级：

1. 环境变量 `NIUMA_WEBSEARCH_URL`
2. `webSearch.order`
3. 旧的 `webSearch.endpoint`：一个接受 `q` 参数、返回普通链接的搜索结果页，例如 `https://www.so.com/s`
4. 必应中国

## 自动切换

- 限流的服务按对方给出的时间休息，没有给出时休息 1 分钟，最长 1 小时；连不上的服务休息 1 分钟。休息中的服务排到最后，其他都失败时仍会再试。
- 单个服务搜索最多等 12 秒，读取正文最多等 30 秒。
- 工具结果的最后一行写明由谁应答、跳过了谁以及原因。

## 隐私与网络策略

- 启用第三方服务后，搜索词会发给它；选择第三方读取正文后，网址会发给它。
- 本机、内网地址以及带用户名密码的网址始终由本机读取，不会发给第三方。
- `sandbox.network` 的禁用联网、允许和拒绝域名、代理、MITM 设置，对搜索服务本身和结果域名都有效。设置了 `allowDomains` 时，要把搜索服务的域名也加进去。
- SearXNG 实例需要在 `settings.yml` 的 `search.formats` 中加入 `json`。
