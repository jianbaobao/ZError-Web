# 第三方组件与许可证

本发行包内含以下开源组件，均按其原始许可证分发。

## ZError

- 上游：https://github.com/Miaozeqiu/ZError
- 许可证：MIT
- 版本：2.3.1（AppImage，来自上游 GitHub Releases，未修改业务代码）

## noVNC

- 上游：https://github.com/novnc/noVNC
- 版本：1.7.0
- 许可证：MPL-2.0
- 许可证全文：`share/novnc/LICENSE.txt`

## Xvfb (X.Org Server)

- 上游：https://www.x.org/
- 许可证：MIT / X11 及组件各自许可证
- 发行版来源：Ubuntu 22.04 软件包 `xvfb`

## x11vnc

- 上游：https://github.com/LibVNC/x11vnc
- 许可证：GPL-2.0-or-later
- 发行版来源：Ubuntu 22.04 软件包 `x11vnc`

## xdotool

- 上游：https://github.com/jordansissel/xdotool
- 许可证：BSD-3-Clause
- 发行版来源：Ubuntu 22.04 软件包 `xdotool`

## xkbcomp (x11-xkb-utils)

- 上游：https://www.x.org/
- 许可证：MIT / X11
- 发行版来源：Ubuntu 22.04 软件包 `x11-xkb-utils`

## Noto Sans CJK

- 上游：https://github.com/notofonts/noto-cjk
- 许可证：SIL Open Font License 1.1
- 发行版来源：Ubuntu 22.04 软件包 `fonts-noto-cjk`

## Mesa 3D (llvmpipe / swrast)

- 上游：https://mesa3d.org/
- 许可证：MIT 及组件各自许可证（LLVM 使用 Apache-2.0 WITH LLVM-exception）
- 发行版来源：Ubuntu 22.04 软件包 `libgl1-mesa-dri`、`libegl-mesa0`、`libglx-mesa0`

## 说明

- 上述二进制来自 Ubuntu 22.04（glibc 2.35），在 Debian 11/12、Ubuntu 20.04+ 等
  较新 glibc 系统上运行。
- 如需要源码，请访问各上游项目；本仓库只做打包与启动封装。
- 本封装脚本以 MIT 许可证发布。
