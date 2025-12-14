# php-go-tracker-08 — 设备识别、GeoIP、Referrer 对比

梳理 PHP Matomo 在 UA/设备、GeoIP、Referrer 解析上的实现，与 Go 当前行为的差异。

## 设备 / User-Agent 解析
- **PHP**：使用 DeviceDetector (PHP 库) 解析 UA，填充 `config_browser_name/version`, `config_os/version`, `config_device_type`, `config_device_brand/model`, `config_client_type`, `config_browser_engine`。默认启用。
- **Go**：`tracker.enrichRequest` 调用 deviceDetector（可启用 via `ENABLE_DEVICE_DETECTOR`）。字段对应：`ConfigBrowserName/Version`, `ConfigOS/Version`, `ConfigDeviceType`, `ConfigDeviceBrand/Model`, `ConfigClientType`, `ConfigBrowserEngine`。
- **差异**：若禁用或无 UA 库则全部为空；Go 默认开启但需要依赖库正确配置。PHP 还可检测 bots 与 capabilities；Go 未暴露 bot 标记，仅 client_type。

## Plugin Detection（浏览器插件）
- **PHP**：根据 fla/java/pdf/qt/realp/ag/wma/cookie 参数填充 config_*，部分 UA 推断。  
- **Go**：`request.go` 解析相同参数，VisitState/insertVisits 写入；功能对齐。

## GeoIP
- **PHP**：GeoIP2/PECL 扩展，Tracker 在解析请求时查 IP，填充 `location_country/region/city/lat/lng`。  
- **Go**：`geoIPLookup`（可选 `ENABLE_GEOIP`，需 MMDB 路径），enrichRequest 时填充相同字段。  
- **差异**：PHP 支持自动更新/本地化；Go 需要手工提供 DB，且未实现自动更新（config 有占位）。

## Referrer 解析
- **PHP**：`plugins/Referrers` 解析 Referer URL、UTM，判定 type/name/keyword；可识别搜索引擎列表、社交等。  
- **Go**：`referrer_parser.go` 解析 `_ref/urlref` + UTM，输出 `RefererType/Name/Keyword`; type 代码与 Matomo 接近。  
- **差异**：搜索引擎列表/社交流量表需比对（Go 实现可能简化）；PHP 还处理跨域/自定义引荐排除。

## Visitor Localtime
- **PHP**：h/m/s 组装访客本地时间；用于报表。  
- **Go**：同样解析 `h/m/s`，写 visit/link；对齐。

## IP 处理
- **PHP**：支持 IPv6、掩码、隐私插件；可存储匿名 IP。  
- **Go**：`ip_processor.go` 支持匿名化（mask 配置），可信代理处理；未实现全套隐私插件（如强制不存 IP）。

## 建议
1. **确保 UA 库依赖可用**：部署时提供 device-detector 数据库/正则；若缺失则字段全空。
2. **完善 Referrer 数据源**：对齐搜索引擎/社交域名列表，支持自定义排除列表。
3. **GeoIP 自动管理**：实现/启用 GeoIP 自动更新或周期 reload，避免过期库。
4. **Bot 标记**：从 UA 解析结果暴露 bot 标志，便于排除或标记 client_type。
5. **隐私选项**：增加关闭 IP 存储/进一步匿名化的开关，贴近 PHP 隐私插件。

## 字段/参数映射详表

| PHP 字段/方法 | Go 对应 | 数据类型 | 是否对齐 | 备注 |
|-------------|---------|---------|---------|------|
| **设备检测（DeviceDetector）** ||||
| `config_browser_name` | `ConfigBrowserName` | `string` | ✅ | 浏览器短码 |
| `config_browser_version` | `ConfigBrowserVersion` | `string` | ✅ | 浏览器版本 |
| `config_os` | `ConfigOS` | `string` | ✅ | OS短码 |
| `config_os_version` | `ConfigOSVersion` | `string` | ✅ | OS版本 |
| `config_device_type` | `ConfigDeviceType` | `int` | ✅ | 0=桌面,1=手机,2=平板 |
| `config_device_brand` | `ConfigDeviceBrand` | `string` | ✅ | 设备品牌 |
| `config_device_model` | `ConfigDeviceModel` | `string` | ✅ | 设备型号 |
| `config_browser_engine` | `ConfigBrowserEngine` | `string` | ✅ | 浏览器引擎 |
| `config_client_type` | `ConfigClientType` | `int` | ✅ | 0=浏览器,1=bot,2=app |
| **GeoIP** ||||
| `location_country` | `LocationCountry` | `string(3)` | ✅ | 国家代码 |
| `location_region` | `LocationRegion` | `string(3)` | ✅ | 地区代码 |
| `location_city` | `LocationCity` | `string(255)` | ✅ | 城市名 |
| `location_latitude` | `LocationLatitude` | `float64` | ✅ | 纬度 |
| `location_longitude` | `LocationLongitude` | `float64` | ✅ | 经度 |
| `location_ip` | `ClientIP` | `VARBINARY(16)` | ✅ | IP地址 |
| **Referrer分类** ||||
| `referer_type` | `RefererType` | `int` | ✅ | 1=直接,2=搜索,3=网站,6=活动,7=社交 |
| `referer_name` | `RefererName` | `string(255)` | ✅ | 来源名称 |
| `referer_keyword` | `RefererKeyword` | `string(255)` | ✅ | 搜索关键词 |
| `referer_url` | `RefererURL` | `string(1500)` | ✅ | 来源URL |
| **插件检测** ||||
| `config_cookie/flash/java/pdf/qt/realp/ag/wma` | `Config*` | `*int` | ✅ | 插件支持标记 |

## 测试覆盖情况对比

### PHP 测试
- `tests/PHPUnit/Unit/DeviceDetectorTest.php` - UA解析测试
- `tests/PHPUnit/Unit/Plugin/GeoIpTest.php` - GeoIP查询测试
- `tests/PHPUnit/Unit/Plugin/ReferrersTest.php` - Referrer分类测试

### Go 测试
- `internal/tracker/devicedetector_test.go` - 设备检测测试
- `internal/tracker/geoip_test.go` - GeoIP查询测试
- `internal/tracker/referrer_test.go` - Referrer解析测试

### 测试差距
- ✅ Go测试覆盖基本对齐PHP
- ⚠️ 需补充：多语言UA测试、边界情况GeoIP、自定义Referrer规则
- **优先级**：中
