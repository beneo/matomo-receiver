# 客户端 IP 获取配置指南

## 架构概览

生产环境典型链路：

```
用户浏览器
    │
    ▼
┌─────────┐
│   WAF   │  (云厂商 WAF / Cloudflare)
└────┬────┘
     │ X-Forwarded-For: 用户真实IP
     ▼
┌─────────┐
│  Nginx  │  (反向代理 / 负载均衡)
└────┬────┘
     │ X-Forwarded-For: 用户真实IP, WAF_IP
     │ X-Real-IP: 用户真实IP
     ▼
┌─────────┐
│ Higress │  (K8s Ingress Gateway)
└────┬────┘
     │ X-Forwarded-For: 用户真实IP, WAF_IP, Nginx_IP
     ▼
┌──────────────────┐
│ matomo-receiver  │  ← RemoteAddr = Higress Pod IP
└──────────────────┘
```

**问题**：`RemoteAddr()` 只能拿到最后一跳代理的 IP（Higress Pod IP），不是用户真实 IP。

**解决**：配置可信代理网段，从 `X-Forwarded-For` / `X-Real-IP` 头获取真实 IP。

---

## 一、各层配置

### 1.1 WAF 层

大多数云 WAF 会自动添加 `X-Forwarded-For` 头，无需配置。

| 云厂商 | 默认行为 |
|--------|----------|
| 阿里云 WAF | 自动添加 `X-Forwarded-For` |
| Cloudflare | 添加 `CF-Connecting-IP` + `X-Forwarded-For` |
| AWS WAF | 自动添加 `X-Forwarded-For` |

### 1.2 Nginx 配置

```nginx
# /etc/nginx/nginx.conf 或 server block

# 设置真实 IP（从 WAF 传来）
set_real_ip_from  10.0.0.0/8;      # WAF 内网段
set_real_ip_from  172.16.0.0/12;   # Docker 网段
real_ip_header    X-Forwarded-For;
real_ip_recursive on;              # 递归查找第一个非可信 IP

location / {
    proxy_pass http://upstream;

    # 传递给下游
    proxy_set_header X-Real-IP       $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header Host            $host;
}
```

### 1.3 Higress / Istio 配置

**Higress ConfigMap**:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: higress-config
  namespace: higress-system
data:
  mesh: |
    defaultConfig:
      gatewayTopology:
        numTrustedProxies: 2  # WAF + Nginx = 2 层代理
```

**Istio EnvoyFilter** (如果需要更细粒度控制):

```yaml
apiVersion: networking.istio.io/v1alpha3
kind: EnvoyFilter
metadata:
  name: xff-trust
  namespace: istio-system
spec:
  configPatches:
  - applyTo: NETWORK_FILTER
    match:
      listener:
        filterChain:
          filter:
            name: envoy.filters.network.http_connection_manager
    patch:
      operation: MERGE
      value:
        typed_config:
          "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
          xff_num_trusted_hops: 2
```

---

## 二、matomo-receiver 配置

### 2.1 环境变量

```bash
# 可信代理网段（逗号分隔 CIDR）
TRUSTED_PROXIES=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16

# IP 处理相关
REQUIRE_AUTH_FOR_IP=true     # cip 参数需要 token_auth
ENABLE_IP_ANONYMIZATION=false
IP_ANONYMIZE_MASK_IPV4=2     # 匿名化时保留的字节数
IP_ANONYMIZE_MASK_IPV6=3
```

### 2.2 Hertz ClientIP 配置（已内置）

`cmd/server/main.go` 中已实现：

```go
// 创建 Hertz server 后立即配置 ClientIP
h := server.New(...)

// 配置 Hertz ClientIP 函数以正确处理代理链
// 只有当 RemoteAddr 落在 TrustedCIDRs 内时，才信任 X-Forwarded-For / X-Real-IP
if trustedCIDRs := parseTrustedCIDRs(cfg.TrustedProxies); len(trustedCIDRs) > 0 {
    opts := app.ClientIPOptions{
        RemoteIPHeaders: []string{"X-Forwarded-For", "X-Real-IP"},
        TrustedCIDRs:    trustedCIDRs,
    }
    h.SetClientIPFunc(app.ClientIPWithOption(opts))
    hlog.Infof("Hertz ClientIP configured with trusted proxies: %s", cfg.TrustedProxies)
} else {
    hlog.Info("No trusted proxies configured, using RemoteAddr directly")
}
```

`parseTrustedCIDRs` 函数解析 CIDR 列表：

```go
// parseTrustedCIDRs 解析可信代理 CIDR 列表
// 输入格式: "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
func parseTrustedCIDRs(s string) []*net.IPNet {
    if s == "" {
        return nil
    }
    var cidrs []*net.IPNet
    for _, cidr := range strings.Split(s, ",") {
        cidr = strings.TrimSpace(cidr)
        if cidr == "" {
            continue
        }
        _, ipNet, err := net.ParseCIDR(cidr)
        if err != nil {
            hlog.Warnf("invalid trusted proxy CIDR %q: %v", cidr, err)
            continue
        }
        cidrs = append(cidrs, ipNet)
    }
    return cidrs
}
```

### 2.3 IP 提取逻辑（internal/handler/adapter.go）

```go
// extractClientIP 使用 Hertz 内置的 ClientIP()
// 已配置 TrustedCIDRs 后，会自动从 X-Forwarded-For 提取真实 IP
func extractClientIP(c *app.RequestContext) string {
    if ip := c.ClientIP(); ip != "" {
        return ip
    }
    // PHP Matomo 默认值，确保 location_ip 不为 NULL
    return "0.0.0.0"
}
```

---

## 三、常见部署场景配置

### 场景 A：阿里云 SLB + ECS

```bash
# SLB 会添加 X-Forwarded-For
TRUSTED_PROXIES=100.64.0.0/10,10.0.0.0/8
```

### 场景 B：Cloudflare + Nginx + K8s

```bash
# Cloudflare IP 段 + 内网
TRUSTED_PROXIES=173.245.48.0/20,103.21.244.0/22,103.22.200.0/22,103.31.4.0/22,141.101.64.0/18,108.162.192.0/18,190.93.240.0/20,188.114.96.0/20,197.234.240.0/22,198.41.128.0/17,162.158.0.0/15,104.16.0.0/13,104.24.0.0/14,172.64.0.0/13,131.0.72.0/22,10.0.0.0/8,172.16.0.0/12
```

> Cloudflare IP 列表：https://www.cloudflare.com/ips/

### 场景 C：AWS ALB + EKS

```bash
# VPC 网段
TRUSTED_PROXIES=10.0.0.0/8,172.31.0.0/16
```

### 场景 D：纯内网测试（无代理）

```bash
# 不配置，直接使用 RemoteAddr
TRUSTED_PROXIES=
```

---

## 四、安全注意事项

### 4.1 为什么必须配置 TrustedCIDRs？

**不配置的风险**：攻击者可以伪造 `X-Forwarded-For` 头来冒充任意 IP。

```bash
# 攻击示例：伪造来源 IP
curl -H "X-Forwarded-For: 1.2.3.4" http://your-domain/matomo.php?...
```

**配置后的行为**：
- 只有当 `RemoteAddr` 落在 `TrustedCIDRs` 内，才信任 `X-Forwarded-For`
- 否则直接使用 `RemoteAddr`（代理 IP）

### 4.2 验证配置是否正确

```bash
# 1. 检查服务端看到的 IP
curl -v "http://your-domain/matomo.php?idsite=1&rec=1"

# 2. 查询 StarRocks 验证
docker exec -i starrocks mysql -P 9030 -h 127.0.0.1 -u root -e "
SELECT HEX(location_ip),
       INET_NTOA(CAST(CONV(HEX(location_ip), 16, 10) AS UNSIGNED)) as ip_string
FROM matomo.matomo_log_visit
ORDER BY idvisit DESC
LIMIT 5;
"
```

### 4.3 不要用 IP 做强身份验证

IP 可能因以下原因不稳定：
- 移动网络切换基站
- 企业出口 NAT
- VPN / 代理
- CGNAT (运营商级 NAT)

**推荐**：IP 仅作为风控弱信号，身份验证使用 token / mTLS / 设备指纹。

---

## 五、故障排查

### 5.1 location_ip 全是代理 IP

**原因**：`TrustedCIDRs` 未配置或配置错误

**排查**：
```bash
# 检查环境变量
echo $TRUSTED_PROXIES

# 检查日志
grep -i "ClientIP\|trusted" /var/log/matomo-receiver.log
```

### 5.2 location_ip 全是 0.0.0.0

**原因**：Hertz `ClientIP()` 返回空字符串

**排查**：
```bash
# 检查 RemoteAddr 格式
# 正常应该是 "10.0.0.1:12345" 这种格式
```

### 5.3 StarRocks "Insert has filtered data" 错误

**原因**：`location_ip` 为 NULL（NOT NULL 约束）

**解决**：确保 `defaultIP()` 兜底返回 `"0.0.0.0"`

---

## 六、参考链接

- [Hertz ClientIP 文档](https://www.cloudwego.io/docs/hertz/tutorials/basic-feature/context/request/)
- [Hertz ClientIP 安全问题讨论](https://github.com/cloudwego/hertz/issues/161)
- [Nginx real_ip 模块](http://nginx.org/en/docs/http/ngx_http_realip_module.html)
- [Cloudflare IP 列表](https://www.cloudflare.com/ips/)
- [PHP Matomo IP 处理](https://github.com/matomo-org/matomo/blob/5.x-dev/core/IP.php)
