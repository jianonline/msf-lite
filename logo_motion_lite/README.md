# MSF Lite Logo — 设计说明

为 MSF Lite fork 设计的可区分视觉标识。原项目 `logo_motion_mizar/` 是 MSF 官方 Mizar 品牌，其 `BRAND_POLICY.md` 明确要求「实质修改的分发版本应使用可区分的项目名称和视觉标识」；本目录即为此 fork 的新 logo。

## 设计思路

**延续家族基因**
- 蓝 → 青渐变（`#0735B8 → #00F0F8`），与 Mizar 官方标识同一色系。
- M 形主笔画，保留 Mizar 的 M 母题。
- 七颗导航节点，呼应「Mizar / 北斗七星」的意象。
- 白色圆角方底应用图标，沿用原版的 App Icon 规范。

**做出 lite 的区分**
- 原版是宽厚的实心丝带 + 折面；本版是更细、更连贯的单一流线，视觉更轻。
- 收敛装饰：去掉原版复杂的折面与动效层，只留一条渐隐的轨道弧（主版）与节点。
- 整体更冷静克制，贴合 `PRODUCT.md` 里的品牌性格 "Calm, precise, technically confident"，一眼是家人但分明是 fork。

## 两个版本

- **主版**（`msf-lite-mark.svg`）：M 丝带 + 底部渐隐轨道弧。推荐。
- **备选**（`msf-lite-mark-alt.svg`）：纯 M，无轨道弧，更极简。

## 文件结构

```
logo_motion_lite/
├── msf-lite-mark.svg          # 主版矢量源（透明底）
├── msf-lite-mark-alt.svg      # 备选矢量源
├── msf-lite-app-icon.svg      # 应用图标矢量源（白色圆角底）
├── msf-lite-favicon.svg       # favicon 矢量源
├── exports/
│   ├── vector/                # 三个矢量源副本
│   ├── transparent/           # 透明 mark PNG：16/32/64/128/256/512/1024/2048
│   ├── app-icon/              # 白色圆角应用图标：16–1024
│   ├── favicon/               # favicon PNG 16/32/48/64 + 多尺寸 .ico
│   ├── motion/                # 动画 WebP（45 帧 / 664px）
│   └── SHA256SUMS             # 全部交付物校验和
├── msf-lite-orbit-weave.svg   # 登录页入场动效矢量源
├── build_motion.py            # 动画 WebP 生成脚本
└── previews/                  # 效果预览图
```

## 渲染方式

本机无 rsvg/inkscape/sharp，使用 macOS 自带 `qlmanage -t -s <size>` 从 SVG 渲染透明 PNG；ICO 由 16/32/48 PNG 用 Python `struct` 打包。所有 SVG 均为纯矢量、无外部依赖、无水印。

## 如何应用（已完成）

主版已覆盖到项目全部引用位置：

主版已覆盖到项目全部引用位置：

- `web/public/logo/`：logo-square.svg / icon-192 / icon-512 / favicon.svg / favicon.ico / apple-touch-icon.png 全部替换。
- `logo.png`（仓库根）、`packaging/unraid/msf.png` 及 `packaging/unraid/root/usr/local/emhttp/plugins/msf/msf.png` 已替换。
- 登录动效：`web/public/logo-motion/msf-lite-orbit-weave.svg`，`LoginLogoShowcase.tsx` 引用已更新。
- README 顶部（中/英）动图改为 `logo_motion_lite/exports/motion/msf-lite-mark-motion.webp`。
- 原资产备份在同级 `msf-lite-logo-backup-<时间戳>/`，可随时回滚。
