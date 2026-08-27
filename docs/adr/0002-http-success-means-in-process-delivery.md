# HTTP 成功只表示进程内送达

本服务在一次 HTTP 请求中的有效 hit 进入进程内异步队列后即可返回成功，不等待 StarRocks commit 或 flush，以保持高流量采集链路异步。仍在队列中、尚未形成恢复记录的 hit，可能因进程退出永久丢失，这是明确接受的吞吐取舍；依据 [ADR 0018](./0018-recover-the-current-translated-batch-before-state-publication.md)，已经翻译的当前 Batch 会先持久化恢复记录并由下一租约持有者尽力补齐，但这不把 HTTP 成功升级成持久接收承诺。实现通过有上限的退避持续重试、优雅退出、恢复记录、报警和日志尽量减少并准确暴露丢失。
