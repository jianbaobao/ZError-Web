# 构建产物

本目录存放发布用的二进制与安装包（体积较大，未纳入 git，仅本地/Release 提供）。

| 文件 | 说明 |
| --- | --- |
| `ZError-Web-linux-x86_64.run` | Linux 自解压安装程序（推荐） |
| `zerror-fnos-x86-2.4.0.fpk` | 飞牛 fnOS 原生应用包 |
| `zerror-web-linux-x86_64.tar.gz` | 透明安装包（install.sh + bundle） |
| `install-remote.sh` | GitHub 一键安装脚本 |
| `SHA256SUMS` | 上述文件的校验和 |

## 校验

```bash
sha256sum -c SHA256SUMS
```

## 构建 zerror-fnos

```bash
cd runtime-go
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o zerror-fnos .
```

无第三方依赖，仅需 Go 1.21+。
