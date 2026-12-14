# Phanthy 账号接入 CLIProxyAPI

这个项目使用 Phanthy 官网链接的 [Phanthy Code Launcher（PCL）](https://www.npmjs.com/package/phanthy-code-launcher) 完成网页授权、读取账号模型目录、续期和发起模型请求。侧车从 PCL 为 OpenCode 启动的临时代理取得连接，在本机向 CPA 提供 OpenAI Chat Completions。原生插件把每个桥接账号交给 CPA 独立管理和轮询。账号登录和续期由云端侧车持有，需要 Node 和 PCL。

[Phanthy 个人套餐](https://code.phanthy.com/token-plan) 将 CLI 权益列在标准版和专业版。先用一个有 CLI 权益的账号验证服务端允许该部署、实际模型请求成功并扣到预期的积分池。浏览器授权成功、模型在目录里和实际能够推理是三个不同的验证点。

## CPA 插件商店安装

适用 CPA v8.1.25 或更新版本。打开 CPA 的「插件商店 → 插件源」，添加以下地址。刷新后搜索 **Phanthy Bridge**，安装并启用。发布包支持 Linux amd64、Linux arm64 和 Windows amd64。

```text
https://raw.githubusercontent.com/baize7815/phanthy-cpa/main/registry.json
```

可用侧栏的 **Phanthy Bridge** 发起浏览器授权，也可以手工导入已启动的外部侧车。

1. 手工接入时，按下方「Linux 云端」的前三步完成 `pcl login` 并启动侧车。插件和侧车需要共享 `127.0.0.1`。登录时使用你自己电脑上的浏览器。
2. 在服务器上请求侧车的 `GET /v1/models`，从返回结果选模型。将 [账号文件示例](phanthy-account-a.example.json) 中的端口、桥接密钥和实际模型 ID 换成你的配置，通过 CPA「凭证文件」上传为 `phanthy-account-a.json`。
3. 用 CPA 请求 `phanthy-chat`。多个账号使用独立的侧车和账号文件，可以用相同别名加入 CPA 轮询。通过原生插件接入时，CPA 直接读取凭证文件中的模型映射。

### 在 CPA 网页里授权

在运行 CPA 的 Linux 服务环境中准备 Node.js 与 `phanthy-code-launcher@0.4.4`。解压本版本的侧车包，为 **CPA 服务进程**设置以下两个环境变量，再重启 CPA。Docker 部署时，PCL、Node 和桥接目录都应在 CPA 容器内可用。把状态目录挂载到持久卷。

```sh
PHANTHY_CPA_BRIDGE_DIR=/opt/phanthy-cpa/bridge
PHANTHY_CPA_STATE_DIR=/var/lib/phanthy-cpa
```

`PHANTHY_CPA_BRIDGE_DIR` 应含可执行的 `bin/opencode`，`PHANTHY_CPA_STATE_DIR` 需要允许 CPA 服务用户写入。也要确保 CPA 服务的 `PATH` 能找到 `pcl` 和 `node`。

随后点击左侧 **Phanthy Bridge**，输入 CPA 管理密钥，点「生成授权链接」。登录 Phanthy 后，把成功页提供的 `code#state` 或含这两个字段的完整网址粘回面板，再点「保存账号」。CPA 会保存该账号的独立凭证，并加载可用的 `phanthy/<模型 ID>`。新增账号时重新发起授权，可用独立浏览器配置切换账号。PCL 按账号持久化登录态，插件在请求时启动和维护对应的本地侧车。签到使用本文的 Windows 桌面备选。

## Linux 云端

1. 在与 CPA 相同的网络命名空间准备 Node 22.13+ 或 24 LTS，以及 `npm install -g phanthy-code-launcher@0.4.4`。如果 CPA 在容器中，容器里的 `127.0.0.1` 和宿主不同。CPA 配置和侧车需要共享回环地址。
2. 在项目目录运行以下命令，为第一个账号建立独立的 PCL 数据目录。执行 `pcl login` 后按终端提示打开官方网页，授权结果回填到发起登录的终端。切换浏览器账号时使用独立浏览器配置或无痕窗口。

   ```sh
   chmod +x bridge/bin/opencode
   export PHANTHY_LAUNCHER_HOME="$HOME/.local/share/phanthy-cpa/account-a"
   install -d -m 700 "$PHANTHY_LAUNCHER_HOME"
   env -u DISPLAY -u WAYLAND_DISPLAY pcl login
   pcl account
   ```

3. 为该账号生成并保管独立的 `PHANTHY_CPA_KEY`（至少 32 个 URL 安全字符，例如 `openssl rand -hex 32`）。把同一个值配置到 CPA 对应的 `api-key`。将项目的 `bridge/bin` 放在该进程 PATH 的最前面，由 PCL 启动本项目适配器。

   ```sh
   export PHANTHY_CPA_PORT=8821
   export PHANTHY_CPA_KEY  # 事先从私有环境配置加载实际值
   PATH="$PWD/bridge/bin:$PATH" pcl opencode
   ```

4. 用带 `Authorization: Bearer <桥接密钥>` 的请求读取该侧车的 `GET /v1/models`。如果希望通过 CPA 自带的 OpenAI 兼容上游接入，可以选一个账号实际可用的模型 ID，填入 [CPA 配置示例](config.example.yaml)。模型列表是在 PCL 会话启动时加载的。需要更新时，运行 `pcl models` 并重新启动该账号的侧车。
5. 第二个账号重复上述步骤，改用独立的数据目录、桥接密钥、端口和 CPA provider 名称。各账号自己支持的模型分别填写。同一个逻辑模型在不同账号中使用相同的 CPA alias，交给 CPA 的 `round-robin` 选择。账号退出或重新授权后，重新启动相应的 PCL 进程。

PCL 持有账号登录态和随会话变化的本地代理密钥。CPA 配置只需要稳定的桥接密钥。迁移服务器时优先在目标服务器重新授权，浏览器仍可在你的电脑上打开。设备资格须由 Phanthy 在目标环境判定，切换账号无需搬运本机桌面客户端凭证。

验证成功后，用云服务器现有的服务管理器守护每个账号的 `pcl opencode` 进程，并保留各自的数据目录。重启服务时 PCL 会重新启动临时代理，CPA 仍使用同一个本地桥接端口和密钥。

### 通过 CPA 实测

保持桥接进程运行，从服务器另开终端测试。下面使用默认 CPA 本地端口和配置示例中的 `phanthy-chat` 别名。

```sh
curl -sS --fail-with-body http://127.0.0.1:8821/v1/models \
  -H "Authorization: Bearer $PHANTHY_CPA_KEY"

curl -sS --fail-with-body http://127.0.0.1:8317/v1/chat/completions \
  -H "Authorization: Bearer $CPA_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"phanthy-chat","messages":[{"role":"user","content":"只回复 OK"}]}'
```

第一条命令使用桥接密钥，第二条使用已有的 CPA 客户端 API key。单账号实测时，只配置示例中的第一个账号。收到模型回复后，在该账号的 `pcl account` 和网页用量记录里核对扣减。两边的密钥保存在服务器的私有配置中。

## 本机 09:00 签到备选

官方活动按北京时间自然日核验，符合条件的用户每天跨设备合计可领一次 300 积分。[Phanthy 活动中心](https://code.phanthy.com/work/activities)

Windows 脚本把当前已登录用户的 PhanthyWork 加到任务计划，按本机时区每日 09:00 打开。适用于本机登录的桌面账号。脚本只启动官方客户端，签到状态应到活动页查看。电脑关机、没有该用户的交互式会话，或已运行实例没有重新触发核验，都会影响签到。

```powershell
.\Install-PhanthyWorkDailyLaunch.ps1 -WhatIf
.\Install-PhanthyWorkDailyLaunch.ps1
```

## 验证

```sh
node --test bridge/bridge.test.mjs
```

模拟验证覆盖 PCL 模型目录、桥接密钥校验、流式请求转发和会话密钥隔离。另用 CPA v8.1.25、PCL v0.4.4 和模拟的 Phanthy 上游验证了两个独立账号共用模型别名时的 A、B、A、B 轮询。真实账号的云端授权、设备资格和额度扣减仍需端到端验证。

## GitHub 与 CPA 插件商店

CPA 可通过 `plugins.store-sources` 添加本项目的注册表。这个源使用 CPA schema 2 的直接安装方式，在注册表中列出当前版本、平台 ZIP 与 SHA-256。发布工作流在 GitHub Release 上传完毕后更新注册表。要进入 CPA 默认目录，需要向官方注册表仓库提交收录 PR。[CPA 官方插件注册表](https://github.com/router-for-me/CLIProxyAPI-Plugins-Store)
