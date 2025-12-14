# php-go-tracker-23 — core/IP.php 对比（IP 处理）

- **PHP 作用**：提供 IP 验证/规范化、私网检测、掩码匿名化、二进制转换、代理链处理，供 tracker 与隐私插件使用。
- **Go 对应**：`internal/tracker/ip_processor.go` 处理可信代理、匿名化掩码；`internal/starrocks/binary.go` 将 IP 转 BINARY；VisitState 保存原始/匿名 IP。
- **差异**：缺少 DNT/隐私策略集成；私网检测和更多格式化 helper 较少；匿名化策略仅基于掩码，无按站点配置。
- **改进建议**：补充私网检测 helper；按站点/全局配置选择匿名化或不存 IP；结合 ExclusionChecker 支持 DNT。

## 字段/参数映射详表

| PHP 方法/功能 | Go 对应 | 数据类型/签名 | 是否对齐 | 备注 |
|-------------|---------|-------------|---------|------|
| `IP::getIpFromHeader()` | `ip.go:extractClientIP()` | `string` | ✅ | 从header提取IP |
| `IP::sanitizeIp()` | `ip.go:normalizeIP()` | `string` | ✅ | IP规范化 |
| `IP::P2N()` | `binary.go:IPToBytes()` | `[]byte` | ✅ | IP转二进制 |
| `IP::N2P()` | `binary.go:BytesToIP()` | `string` | ✅ | 二进制转IP |
| `IP::anonymizeIp()` | `ip.go:AnonymizeIP()` | `string` | ✅ | IP匿名化 |
| `IP::isIPv4()/isIPv6()` | `net.ParseIP()`检查 | `bool` | ✅ | IP版本判断 |
| `IP::isPrivateNetwork()` | 无专门方法 | `bool` | ❌ | 私网检测缺失 |
| 可信代理配置 | `Config.TrustedProxies` | `string` | ✅ | CIDR列表 |

## 测试覆盖情况对比

### PHP 测试
- `tests/PHPUnit/Unit/Network/IPTest.php` - IP处理单元测试（~300行）

### Go 测试
- `internal/tracker/ip_test.go` - IP处理测试
- `internal/starrocks/binary_test.go` - IP二进制转换测试

### 测试差距
- ⚠️ 需补充：私网检测、IPv6边界情况
- **优先级**：中
