# Git Workbench for fnOS

在飞牛 fnOS 桌面打开 Git 工作区。此独立应用参考 GitHub Desktop 的操作流程，使用自己的界面与品牌。

## 功能

- 在「打开仓库」弹窗中浏览飞牛已授权目录，点「打开仓库」进入识别到的 Git 仓库。也可以手动输入绝对路径。
- 查看和切换本地分支。Git 会在切换可能覆盖本地改动时拒绝操作。
- 查看工作区的文本 diff，勾选文件并创建提交。提交使用勾选文件当前的工作区版本，保留其他文件已有的暂存状态。
- 提交历史并排列出提交、该次提交的所有变更文件，以及当前文件的 diff。合并提交与第一父提交比较。较大的 diff 分批显示，可点击「显示更多」。
- 将已有本地仓库发布到个人 GitHub，或连接现有的 HTTPS 远程仓库并推送当前分支。新建分支、Fetch 和 Pull 为预留入口。

## 发布和推送

- 打开带有本地提交的仓库，点击「发布仓库」。可以输入名称和 GitHub Personal Access Token，创建个人 GitHub 仓库并推送当前分支。新仓库默认私有。
- 如果已经在 GitHub 或其他 Git 服务创建了仓库，选择「连接已有仓库」，填入不带凭据的 HTTPS clone 地址。连接后点击「推送」，填写访问令牌。其他 Git 服务若要求特定用户名，可以同时填写。
- 每次推送只发送当前分支到 `origin` 的同名分支。遇到远程分支分叉时 Git 会拒绝推送。令牌只在当前请求中使用。通过 HTTPS 登录飞牛可以加密浏览器到 NAS 的传输。
- 在 GitHub 中，创建私有仓库可使用具有 `repo` 权限的经典令牌。细粒度令牌需要建库权限和对新仓库的 Contents 写权限。 [GitHub 创建仓库权限](https://docs.github.com/en/rest/repos/repos#create-a-repository-for-the-authenticated-user)

## 飞牛安装

从 `dist/` 按设备架构选包，Intel/AMD 选 `amd64`，ARM 64 位选 `arm64`。两个版本均可在「应用中心 → 手动安装」上传测试包。

### fnOS 1.1.18

1. 选文件名带 `legacy` 的包。安装向导里的仓库目录可以留空。已有仓库可以填入其绝对路径或上一级目录，例如 `/vol1/项目`。
2. 给应用授予已有仓库的读写权限，或把要管理的仓库放在应用创建的 `gitworkbench` 共享目录。改变飞牛应用授权后重启 Git Workbench。
3. 登录飞牛管理员账号，从飞牛桌面打开 Git Workbench。如果系统未向应用提供管理员身份，页面会显示浏览器授权码。
4. 复制授权码，在「应用中心 → 已安装 → Git Workbench → 设置」粘贴并保存，然后回到应用，点击「我已授权，打开应用」。

浏览器授权只需要做一次。更换浏览器或清除站点数据后可重新授权，新的授权会替换旧的。兼容版使用飞牛原有 CGI 入口和本机私有 Socket。Git 操作仅覆盖管理员授予的仓库目录。

### 支持统一网关的版本

选文件名不带 `legacy` 的包。清单最低版本为 `1.1.3100`。给 Git Workbench 授予仓库读写权限并重启应用，再通过飞牛管理员账号从桌面打开。

如果 Git 提示缺少提交者，在提交面板展开「指定提交者」，填写姓名和邮箱。应用运行在飞牛创建的独立账户下。首版面向管理员自己的可信仓库。Git hooks 和签名提交暂未接入。遇到合并或变基进行中的仓库，请先用终端处理。

## 本机开发

需要 Go 1.25+ 和 Git 2.23+。前端是原生 HTML、CSS、JavaScript，无需 npm 或额外前端构建。

```sh
go run .
```

打开 [本机预览](http://127.0.0.1:8657)，浏览本机目录或输入仓库绝对路径。预览服务仅在回环地址监听。

- `web/` 是界面，由 Go 服务嵌入。
- `git.go` 封装 Git 操作，`main.go` 提供本机 HTTP 和飞牛 Unix Socket 服务。
- `packaging/fnos/` 是飞牛应用清单、图标和生命周期脚本。

## 重新打包

安装飞牛官方 [fnpack](https://developer.fnnas.com/docs/cli/fnpack/) 1.3.3 或支持 `build --nosign` 的更新版本。

```sh
./packaging/build-fpk.sh
./packaging/build-fpk.sh --legacy
./packaging/build-fpk.sh --legacy amd64
```

第一条构建统一网关包，第二条构建两个架构的兼容包，第三条只构建 x86-64 兼容包。输出写入 `dist/`。`GO_BIN` 和 `FNPACK_BIN` 可指定工具路径。`dist/` 和下载缓存由 Git 忽略，源码可以提交到 GitHub。公开发布 FPK 时，请先按飞牛开发者文档为安装包签名。

FPK 随包提供 Dugite Native 2.56.1 的 Git 可执行文件、Git 许可证、对应 Git 源码及构建脚本。Linux 上随包 Git 需要 glibc 2.34+ 和 zlib，HTTPS 传输使用系统 libcurl，启用脚本在随包 Git 无法启动时会尝试系统 Git。 [Dugite Native 发布](https://github.com/desktop/dugite-native/releases/tag/v2.56.1) · [Git 源码](https://www.kernel.org/pub/software/scm/git/)
