# 不回填 CustomDimensions 的上一行 time_spent

Matomo PHP 只在站点配置了启用的 action-scope Custom Dimension 且 `time_spent_ref_action > 0` 时，才更新上一条 `log_link_visit_action.time_spent`。生产 `matomo_custom_dimensions` 当前为 0 行，覆盖 2026-07-29 至 2026-08-27 的 StarRocks 审计记录中也没有该表的变更；2026-08-01 至 2026-08-14 的 811,827 条 link 中，五个 action dimension 列没有一条非空。现有下游数据模型使用的是 `time_spent_ref_action`，没有使用 `time_spent`。

因此，上一行 `time_spent` 回填不属于当前支持范围，删除 `updateLinkTimeSpent` 写入，只保留当前 link 的 `time_spent_ref_action`。现有 `time_spent` 非空值是 Go 无条件回填造成的额外行为，不再按“缺失率”补齐。该决定同时消除主键不命中时 partial upsert 插入默认值幻影行的路径。未来若生产启用 action-scope Custom Dimension，必须先读取真实站点配置，再按 PHP 的条件语义重新设计，并使用不会在目标行缺失时插入新行的写法。
