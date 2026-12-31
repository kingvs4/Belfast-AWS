# Belfast-AWS

[![修复分支 aws-r39](https://img.shields.io/badge/branch-aws--r39-155E75?style=flat-square&logo=github)](https://github.com/kingvs4/Belfast-AWS/tree/aws-r39)
[![Go 1.27.2](https://img.shields.io/badge/Go-1.27.2-007D9C?style=flat-square&logo=go&logoColor=white)](go.mod)
[![SQLite](https://img.shields.io/badge/SQLite-embedded-174B72?style=flat-square&logo=sqlite&logoColor=white)](internal/db/migrations)
[![GPL v3](https://img.shields.io/badge/license-GPL--3.0-47642D?style=flat-square)](LICENSE)

Belfast-AWS 是《碧蓝航线》开源私服服务端 Belfast 的社区维护分支。服务端用 Go 编写，网关与游戏服共用一个端口，玩家存档保存在 SQLite 中。可选的 Svelte 管理后台支持管理舰船、活动和奖励。

**[查看修复清单](CHANGELOG.md#r7-至-r39-修复清单) · [升级已有存档](#升级已有存档) · [从源码构建](#从源码构建) · [配置服务端](#配置服务端) · [待复测项目](CHANGELOG.md#待复测清单)**

## aws-r39 有哪些变化

本分支从 r6 继续维护，收录 r7 到 r39 共 33 版修复。近期改动主要针对国服数据。

| 玩法 | 修复内容 |
| --- | --- |
| 岛屿 | 货运科技影响新订单航程。青芽苗圃可扩到六格，旧档会按已完成的研究补齐格位和岗位。[货运](CHANGELOG.md#r38) · [苗圃](CHANGELOG.md#r39) |
| 出击与档案 | 修正全歼第三星、困难关次数和单舰维修。BossRush 可恢复连战进度，档案券按系列计费。[章节](CHANGELOG.md#r16) · [档案进度](CHANGELOG.md#r25) · [档案券](CHANGELOG.md#r26) |
| 活动与奖励 | 前哨战的两个活动页共享领奖记录。冬日贺卡、通行证和大舰队补给分别保存进度。[前哨战](CHANGELOG.md#r32) · [补给](CHANGELOG.md#r34) · [冬日心愿](CHANGELOG.md#r36) |
| 港口与舰船 | 港口购物车整单结算，船坞可批量锁船。修正首获自动锁定、META 课程和限时外观续期。[购物车](CHANGELOG.md#r7) · [首获锁船](CHANGELOG.md#r14) · [外观](CHANGELOG.md#r19) |

**验证进度**　服务端已通过编译和定向回归，完整回归与移动客户端实测待完成。相关限时活动默认停用，支付入口关闭。九个科技箱和改造图纸掉落池暂用等概率抽取，国服实际概率待核实。[掉落池明细](CHANGELOG.md#r33)

<details>
<summary>按版本查找修复（r7–r39）</summary>

[r7 港口购物车与存档](CHANGELOG.md#r7) · [r8 换装箱、岛屿科技与 JUUs](CHANGELOG.md#r8) · [r9 牧场研究](CHANGELOG.md#r9) · [r10 JUUs 回复顺序](CHANGELOG.md#r10) · [r11 邀请函计数](CHANGELOG.md#r11) · [r12 冬日贺卡次数](CHANGELOG.md#r12)

[r13 兵装重铸与周回伏击](CHANGELOG.md#r13) · [r14 首获锁船与好感度](CHANGELOG.md#r14) · [r15 冬日送卡与 META 课程](CHANGELOG.md#r15) · [r16 章节全歼第三星](CHANGELOG.md#r16) · [r17 大舰队商店与 CG](CHANGELOG.md#r17) · [r18 特殊兵装仓库](CHANGELOG.md#r18)

[r19 限时头像框与聊天框](CHANGELOG.md#r19) · [r20 特装原型月上限](CHANGELOG.md#r20) · [r21 困难关与限次关](CHANGELOG.md#r21) · [r22 地图单舰维修](CHANGELOG.md#r22) · [r23 国服外观](CHANGELOG.md#r23) · [r24 战斗界面图鉴](CHANGELOG.md#r24)

[r25 作战档案进度](CHANGELOG.md#r25) · [r26 BossRush 档案券](CHANGELOG.md#r26) · [r27 前哨战日程](CHANGELOG.md#r27) · [r28 国服舰船图鉴](CHANGELOG.md#r28) · [r29 冬日通行证与折扣券](CHANGELOG.md#r29)

[r30 归航献礼与科研追赶](CHANGELOG.md#r30) · [r31 前哨战领奖](CHANGELOG.md#r31) · [r32 前哨战剧情](CHANGELOG.md#r32) · [r33 科技箱与改造图纸](CHANGELOG.md#r33) · [r34 大舰队补给](CHANGELOG.md#r34)

[r35 冬日贺卡效果](CHANGELOG.md#r35) · [r36 冬日心愿](CHANGELOG.md#r36) · [r37 指定舰出征经验](CHANGELOG.md#r37) · [r38 岛屿货运与首泊位](CHANGELOG.md#r38) · [r39 青芽苗圃扩建](CHANGELOG.md#r39)

</details>

## 升级已有存档

升级前请备份完整的 SQLite 数据库，并保留与旧库配套的服务端和数据目录。r6 之后新增七个数据库迁移，覆盖 CG 立绘、科研、连战、生涯记录、特殊兵装容量、限时外观和档案券实付记录。[迁移脚本 0100–0106](internal/db/migrations)

建议先结清进行中的 BossRush 档案委托。旧委托缺少实付记录，升级后取消这类委托会退回零张档案券。回退版本时请一并还原升级前的数据库备份。[档案券结算规则](CHANGELOG.md#r26)

## 从源码构建

使用 Go 1.27.2 和 Make。构建管理后台还需要 Node.js 和 npm。在仓库根目录执行以下命令。

```sh
git switch aws-r39
make admin
make build
```

`make admin` 会安装前端依赖并把页面写入 `internal/admin/dist`。只需服务端时可跳过这一步。修改前端后，重新执行 `make admin` 和 `make build`，将新页面嵌入 `bin/belfast`（Windows 下为 `bin/belfast.exe`）。

游戏数据在运行时读取。请将 `data/` 保存在工作目录下，或将 `BELFAST_DATA` 指向包含各区子目录的路径。[构建规则](Makefile) · [前端源码](admin) · [各区数据](data)

## 配置服务端

默认区域为 `EN`。使用国服数据时指定 `--region CN`。以下示例从仓库根目录启动本机服务，关闭管理后台。

```sh
./bin/belfast --region CN --listen 127.0.0.1:80 --admin=""
```

| 参数或环境变量 | 默认值 | 用途 |
| --- | --- | --- |
| `--region` | `EN` | 数据区，可选 `CN`、`EN`、`JP`、`KR`、`TW` |
| `BELFAST_DATA` | `data` | 各区数据的根目录 |
| `--db` | `.cache/belfast.db` | SQLite 存档路径 |
| `--listen` | `0.0.0.0:80` | 网关和游戏服共用的监听地址 |
| `--server-host` | `127.0.0.1` | 服务器列表中发给客户端的地址 |
| `--server-port` | `80` | 服务器列表中发给客户端的端口 |
| `--upstream-gateway` | 所选区域的官方网关 | 转发资源哈希请求 |
| `--admin` | `127.0.0.1:8081` | 管理后台监听地址，传空字符串可关闭 |

启用后台时，可通过 `BELFAST_ADMIN_PASSWORD` 设置管理密码。单元测试可按包运行，例如在设置 `GOMAXPROCS=2` 后执行 `go test -p=2 -parallel=1 ./internal/db`。

## 项目结构与历史

| 路径 | 内容 |
| --- | --- |
| [cmd/belfast](cmd/belfast) · [internal/entrypoint](internal/entrypoint) | 服务端入口与命令行参数 |
| [internal/game](internal/game) · [internal/protocol](internal/protocol) | 游戏逻辑、协议处理及回归测试 |
| [internal/db](internal/db) · [internal/admin](internal/admin) | 数据库、迁移脚本与后台接口 |
| [data/CN](data/CN) | 国服配置表与服务端掉落池 |

`main` 为正式分支，`dev` 用于日常开发，`aws-r39` 收录本轮修复。r6 汇集了早期 86 项逐文件记录和社区补丁 1–175，涉及指挥喵、新手任务、指挥官手册、潜艇、世界 Boss、科研和活动复刻。[r6 验证记录](CHANGELOG.md#合并与验证) · [补丁 1–175](CHANGELOG.md#社区修复补丁逐条记录) · [早期修复](CHANGELOG.md#早期逐文件记录)

## 开源协议与致谢

本项目基于 ggmolly 等原作者及贡献者开发的 Belfast，沿用 GNU General Public License v3.0。感谢原项目贡献者和碧蓝海事局 Wiki 编者。[catgirl-systems/belfast](https://github.com/catgirl-systems/belfast) · [LICENSE](LICENSE)

Belfast-AWS 由玩家社区独立维护，与《碧蓝航线》官方无关。
