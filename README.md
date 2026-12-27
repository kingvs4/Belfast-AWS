# Belfast-AWS

《碧蓝航线》私服服务端 Belfast 的修复维护分支，Go 语言编写，可与官方移动客户端配合使用（无需越狱或 Root）。

本仓库基于上游开源项目 [catgirl-systems/belfast](https://github.com/catgirl-systems/belfast)（原作者 ggmolly 等，见仓库内 LICENSE，GPL-3.0），整合了两批修复成果，作为后续长期开发的版本基线：

1. **早期主源码修复**：指挥喵、新手任务、指挥官手册、潜艇、主线战斗、世界 Boss / META、科研、商店、岛屿等系统。
2. **AWS 夜班修复补丁 1–175**：以活动、复刻、任务、奖励、建造及相关系统修复为主。

两批修复已通过 **r6 正式合并**进入主源码，编译及单元测试通过。逐项修复内容见 [CHANGELOG.md](CHANGELOG.md)。

## 主要功能

- 网关与游戏服同端口运行，支持 CN / EN / JP / KR / TW 多区游戏数据
- 主线战斗、潜艇编队、双舰队、指挥喵、科研、商店、宿舍、岛屿等系统
- 活动与复刻：建造、商店、任务、投票、积分、小游戏、世界 Boss / META
- 后台管理（admin）：Svelte 前端，嵌入 Go 二进制，含活动开关、GM 等功能
- SQLite 数据库，含完整迁移文件（`internal/db/migrations/`）

## 修复成果（r6）

- 早期主源码修复 86 项，逐文件记录见 CHANGELOG
- 指挥官手册 43 页，覆盖 199 项任务
- 夜班补丁 1–175 逐条中文说明（171 份补丁差异 + 4 份设计/调研记录，涉及 300 个文件）
- r6 合并：编译与单元测试通过

## 版本状态与验收口径

| 范围 | 状态 |
|---|---|
| 早期主源码修复（岛屿除外） | ✅ 已由维护者本人实机测试 |
| 岛屿系统 | 🟡 待完整实机测试 |
| 夜班补丁 1–175 | 按各项实际测试记录标注（见 CHANGELOG） |
| r6 合并版本 | ✅ 编译单测通过，整体实机回归暂缓 |

周年宴会白屏、Juus「无效操作 1」提示等问题，详见 [待复测清单](CHANGELOG.md#待复测清单)。

## 编译环境

- Go 1.27.2（见 `go.mod`）
- 后台前端（可选）：Node.js + npm（`admin/`，Svelte + Vite）
- 数据库：SQLite（内嵌，无需单独安装）

## 编译方法

```bash
# 构建服务端（产物 bin/belfast，Windows 下 bin/belfast.exe）
make build

# 构建后台前端（嵌入服务端前执行）
make admin

# 运行单元测试
go test ./...
```

## 配置说明

服务端通过命令行参数与环境变量配置，无配置文件。常用参数：

| 参数 / 环境变量 | 默认值 | 说明 |
|---|---|---|
| `--region` | 区域默认值 | 客户端区域（CN/EN/JP/KR/TW），游戏数据从 `$BELFAST_DATA/<region>` 读取 |
| `--db` | `.cache/belfast.db` | SQLite 数据库路径 |
| `--listen` | `0.0.0.0:80` | 监听地址（网关与游戏服共用） |
| `--server-host` | `127.0.0.1` | 下发给客户端的游戏服地址 |
| `--server-port` | `80` | 下发给客户端的游戏服端口 |
| `--upstream-gateway` | 该区官方网关 | 官方网关地址（资源哈希转发） |
| `--admin` | `127.0.0.1:8081` | 后台监听地址，空字符串禁用 |
| `--admin-password` / `BELFAST_ADMIN_PASSWORD` | 空 | 后台密码，建议用环境变量传入 |

示例：

```bash
BELFAST_ADMIN_PASSWORD='请改成你自己的密码' ./bin/belfast --region CN --server-host 127.0.0.1
```

> 注意：玩家存档、运行数据库、密码与密钥不要提交到仓库；`.gitignore` 已排除 `.env`、`config.toml`、编译产物与运行状态文件。

## 目录结构

```
cmd/belfast/        服务端入口
internal/
  entrypoint/       命令行与启动逻辑
  game/             游戏逻辑（活动、战斗、商店等）
  gateway/          网关
  connection/       网络连接层
  packets/          协议包分发
  protobuf/         生成的 protobuf 代码
  db/               数据库层与 migrations/ 迁移文件
  admin/            后台服务（嵌入前端构建产物）
  region/           区域数据选择
admin/              后台前端源码（Svelte）
data/               各区游戏配置数据（CN/EN/JP/KR/TW）
```

## 分支与版本

- `main`：正式版本
- `dev`：日常开发
- `r6` 标签：当前完整修复基线（早期修复 + 夜班补丁 1–175）

## 许可证与致谢

本项目遵循 GNU General Public License v3.0，见 [LICENSE](LICENSE)。原项目作者与上游仓库信息保留如上；本分支的修复记录见 [CHANGELOG.md](CHANGELOG.md)。

本项目为非官方粉丝维护项目，与《碧蓝航线》官方无关。
