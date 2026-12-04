# 发布手册

MSF Lite 的 Linux、Unraid 和 Docker 资产必须由 `main` 上同一个干净 tag checkout 构建；不要移动 tag、覆盖历史 Release 或使用 `gh release upload --clobber` 替换已发布资产。

## 1. 发布前检查

```bash
git switch main
git pull --ff-only
npm --prefix web test
npm --prefix web run check
bash scripts/compliance/audit-compliance.sh
go vet ./...
go test ./...
git status --short
```

最后一条必须无输出。发布版本以 `0.2.19` 这类不带 `v` 的值传给 Make，tag 使用 `v0.2.19`。

## 2. 创建不可变 tag

在与最终候选构建完全相同的 `main` commit 上执行：

```bash
VERSION=0.2.19
git tag -a "v$VERSION" -m "v$VERSION"
git push origin "v$VERSION"
```

tag push 会自动触发两个工作流（无需重复手动触发 `workflow_dispatch`）：

- `Release assets`：构建 Linux amd64/arm64 与 Unraid PLG 资产，验证通过后一次性创建 GitHub Release。
- `Docker GHCR`：构建并验证 `host-tun`、`macvlan-tun`，再推送 amd64/arm64 多架构镜像到 `ghcr.io/jianonline/msf-lite`。

两个工作流都会确认：

- checkout 工作区干净；
- tag commit 等于 `HEAD` 并可从 `origin/main` 到达；
- 二进制嵌入的 source/tag commit 与 tag 一致；
- Go build metadata 包含 `vcs.modified=false`；
- Docker OCI `org.opencontainers.image.revision` 等于同一 commit。

## 3. 发布资产

GitHub Release 包含 8 个资产：

- Linux amd64/arm64 tarball 及 SHA-256（4 个）：
  - `msf-lite-linux-amd64.tar.gz` / `msf-lite-linux-amd64.tar.gz.sha256`
  - `msf-lite-linux-arm64.tar.gz` / `msf-lite-linux-arm64.tar.gz.sha256`
- Unraid `.txz`、`.plg` 及 SHA-256（4 个）：
  - `msf-lite-<version>-x86_64-1.txz` / `msf-lite-<version>-x86_64-1.txz.sha256`
  - `msf-lite.plg` / `msf-lite.plg.sha256`

## 4. 本地发布构建

tag 已存在并指向当前干净 `HEAD` 时，可在本地构建 Linux 与 Unraid 资产：

```bash
VERSION=0.2.19
make release-assets VERSION="$VERSION" RELEASE_TAG="v$VERSION" GITHUB_REPO="jianonline/msf-lite"
```

## 5. 发布后核验

```bash
VERSION=0.2.19
gh release view "v$VERSION" --repo jianonline/msf-lite --json tagName,targetCommitish,assets
docker buildx imagetools inspect "ghcr.io/jianonline/msf-lite:v$VERSION"
```

确认 GitHub Release 包含全部 8 个安装资产和 SHA-256，GHCR 同时存在 `v$VERSION` 和 `latest`，且 revision 与 Release tag commit 相同。

## 6. 分支与失败处理

- 长期只保留 `main`；发布工作流不得向 `main` 自动追加提交，历史发布由不可变 Git tag 和 GitHub Release 保留。
- 任何测试、合规检查、来源或摘要检查失败，都不要创建 GitHub Release。
- 正式 tag 推送前必须完成候选构建；tag 一旦推送不再移动或覆盖，如需修复请使用新的补丁版本。
