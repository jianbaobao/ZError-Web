# 构建产物

发布用二进制与安装包（体积较大，未纳入 git）。

| 文件 | 说明 |
| --- | --- |
| `ZError-Web-linux-x86_64.run` | Linux 自解压安装程序 |
| `zerror-fnos-x86-2.4.1.fpk` | 飞牛 fnOS 原生应用包 |
| `zerror-web-linux-x86_64.tar.gz` | 透明安装包（install.sh + bundle） |
| `install-remote.sh` | GitHub 一键安装脚本 |
| `SHA256SUMS` | 校验和 |

## 构建 zerror-fnos

```bash
cd runtime-go
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o zerror-fnos .
```

依赖 Go 1.21+；SQLite 使用纯 Go 驱动，无需 cgo。
