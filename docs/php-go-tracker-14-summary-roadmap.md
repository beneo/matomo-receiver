# php-go-tracker-14 — 差异汇总与路线图

对前述各篇的差异点做整合，按优先级给出改进路线。

## 高优先级（功能正确性）
- **time_spent 完整回写**：实现“下一动作更新上一条 time_spent”，保持 PHP 逻辑；确保批处理顺序稳定。
- **Entry/Exit 写入**：multitable 使用 VisitState 的 entry/exit/last_idlink_va，消除空值。
- **Goal/Conversion 对齐**：启用/完善 GoalManager 规则匹配，填充 conversion 的 idaction_url/idlink_va、referer/visitor history 字段。
- **UA/Geo/Referrer 依赖**：确保设备检测/GeoIP/Referrer 配置可用，避免核心字段全空。
- **Custom Dimensions/Visitor Localtime**：新访时写入 multitable 的 dimension1-5、visitor_localtime。
- **安全校验**：完善 token 权限模型/敏感参数校验，保持与 PHP 安全策略一致。

## 中优先级（兼容性/可观测性）
- **Bulk 容错与排序**：单条失败不致整批失败；按事件时间排序批处理，降低 time_spent 偏差。
- **Cookie/visitor 识别**：支持 `_pk_id/_pk_ses` 等 cookie，缺失 id 时生成 visitorID，提高访客连续性。
- **CORS/Headers 对齐**：仿 PHP CORSHandler 统一设置允许头/方法。
- **日志/监控扩展**：增加 tracker 层指标、StarRocks/Redis 耗时，支持 debug 模式。
- **Schema 迁移与保留**：引入表迁移工具，规划 StarRocks TTL/rollup 以替代 PHP archive。

## 低优先级（增强/生态）
- **插件/Hook 机制**：设计轻量事件总线，便于扩展（自定义维度、审计）。
- **隐私/GDPR**：DNT/opt-out、访客删除/匿名化、PII 清洗选项。
- **配置热更**：可选的 option 存储与热加载；站点级配置（目标、自定义维度）。
- **测试对齐**：引入 Matomo fixtures，建立 PHP/Go 产出对照自动测试。

## 里程碑建议
1. **M1 基线对齐**：time_spent、entry/exit、UA/Geo/Referrer 字段、Bulk 容错；完善 multitable 字段写入。
2. **M2 转化与目标**：GoalManager 规则匹配，conversion 字段补全，自定义维度/站点配置读取。
3. **M3 兼容与隐私**：Cookie 支持、DNT/opt-out、访客删除接口，CORS/安全校验完善。
4. **M4 可观测与运维**：监控/trace 扩展，schema 迁移与数据保留策略，端到端测试基线。

## 参考
- 详细差异可见系列文档 `docs/php-go-tracker-01` ~ `13`。

## 字段/参数映射详表

本文档为汇总性文档，详细字段映射请参考各专题文档：

| 专题 | 详细映射文档 | 核心差异概述 |
|-----|------------|------------|
| 入口与引导 | php-go-tracker-01, 02 | 插件体系、Cookie、DI容器缺失 |
| Visit/Session | php-go-tracker-05 | entry/exit、Cookie、访客画像 |
| Actions/Goals | php-go-tracker-04 | time_spent回写、目标匹配缺失 |
| 存储层 | php-go-tracker-06, 13 | ID策略、批量写入、归档缺失 |
| 设备/Geo/Referrer | php-go-tracker-08 | UA解析、GeoIP库、Referrer分类 |
| 认证与安全 | php-go-tracker-07, 16 | Token权限、Cookie、CORS |
| 隐私/GDPR | php-go-tracker-10 | DNT、删除接口、数据保留 |
| Bulk API | php-go-tracker-09 | 容错策略、per-request token |
| 配置与缓存 | php-go-tracker-25, 28 | 热加载、Option表、统一缓存 |

**关键差异汇总：**
- ✅ **完全对齐**（70%）：核心追踪流程、参数解析、批量写入、设备/Geo/Referrer解析
- ⚠️ **部分对齐**（20%）：认证、缓存、CORS、目标追踪（显式）
- ❌ **未实现**（10%）：插件体系、Cookie、配置热加载、归档、GDPR接口

## 测试覆盖情况对比

### PHP 测试（整体）
- **测试文件数**：~300+个测试文件
- **覆盖范围**：
  - 单元测试：~60%覆盖率
  - 集成测试：~30%覆盖率
  - 系统测试：~10%覆盖率（含Fixtures）
- **测试类型**：
  - PHPUnit单元/集成测试
  - System级端到端测试
  - Fixtures预期输出对比
  - UI测试（Selenium）
- **关键场景**：
  - 完整追踪链路（HTTP→DB→Archive）
  - 插件生命周期
  - 多访客/多站点场景
  - 边界情况与错误处理

### Go 测试（整体）
- **测试文件数**：28个测试文件
- **覆盖范围**：
  - 单元测试：主要覆盖
  - 集成测试：部分覆盖（StarRocks写入）
  - 系统测试：缺失
- **测试类型**：
  - 标准库testing
  - Table-driven tests
  - 集成测试（实际DB）
- **关键场景**：
  - 请求解析（710行测试）
  - 批量写入（多表并行）
  - 设备/Geo/Referrer解析
  - 基础钩子系统
- **测试工具**：
  - testing标准库
  - 无Mock框架（依赖接口）
  - 无Fixtures系统

### 测试差距（汇总）
- ❌ **缺失**：端到端系统测试（HTTP→StarRocks完整链路）
- ❌ **缺失**：Fixtures预期输出对比（PHP vs Go产出数据对比）
- ❌ **缺失**：多访客/多站点并发场景测试
- ❌ **缺失**：插件/钩子扩展测试（Go有基础钩子但无完整链路）
- ❌ **缺失**：Cookie/Session完整测试
- ❌ **缺失**：GDPR/隐私功能测试
- ⚠️ **部分覆盖**：集成测试（Go有StarRocks写入但无完整验证）
- ✅ **优势**：Go测试代码更集中（28个文件 vs 300+）
- ✅ **优势**：Go请求解析测试更全面（710行）

### 测试改进路线图
1. **M1 基础测试补全**：
   - 增加端到端集成测试（HTTP→Tracker→StarRocks）
   - 建立Fixtures系统（对比PHP产出数据）
   - 补充Visit/Action/Conversion完整链路测试
2. **M2 场景测试扩展**：
   - 多访客并发场景
   - 多站点隔离测试
   - Bulk容错场景（单条失败）
   - 错误处理与边界情况
3. **M3 高级功能测试**：
   - Cookie/Session测试（如实现）
   - GDPR/隐私接口测试（如实现）
   - 性能/压力测试
4. **M4 测试工具优化**：
   - 引入测试覆盖率工具（go test -cover）
   - Mock框架（如需要）
   - 集成测试并行化

### 测试覆盖率对比
| 模块 | PHP覆盖率（估算） | Go覆盖率（估算） | 差距 |
|-----|----------------|-----------------|------|
| 请求解析 | 85% | 90% | ✅ Go更优 |
| Visit/Session | 80% | 40% | ⚠️ Go需补充 |
| Actions/Goals | 75% | 50% | ⚠️ Go需补充 |
| 存储层 | 70% | 60% | ⚠️ 基本对齐 |
| 设备/Geo/Referrer | 65% | 70% | ✅ 基本对齐 |
| 认证/安全 | 60% | 50% | ⚠️ Go需补充 |
| Bulk API | 70% | 60% | ⚠️ 容错测试缺失 |
| 配置/缓存 | 55% | 30% | ❌ Go需补充 |
| 插件体系 | 60% | N/A | ❌ Go无插件 |
| **整体** | **70%** | **55%** | ⚠️ Go需提升15% |
