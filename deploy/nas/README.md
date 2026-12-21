# Orbit 的 Kubernetes 加密存储

目标是让拥有 NAS 共享目录读取权限的人，即使在 Orbit 运行期间，也无法从新卷直接读到代码、文件名、分支和提交信息、账号、发布、审计或回收站内容。

| 位置 | 用途 |
| --- | --- |
| `/nas` | 新的空白 NAS PVC。只放密文、gocryptfs 的加密配置、目录随机数与单实例锁 |
| `/legacy` | 仅迁移 Job 挂载，旧服务数据目录，**只读** |
| `/run/orbit/plain` | 容器私有的 FUSE 解密视图，挂载点在内存卷，绝不能放在 NAS 上或传播到宿主机 |
| `/run/orbit-key/password` | 单独的 Kubernetes Secret，只读文件，权限 0400 |
| `/tmp` 和 `/run/orbit` | 内存工作目录。服务数据按需读写，不需要把整个 NAS 解密到内存 |

访问网页和 Git 继续用原账号、密码或授权令牌。Pod 用独立的随机密钥自动解锁存储。修改网页密码不会更换存储密钥。密钥不进入 Git、镜像、命令行或 Pod 环境变量。

## 1. 准备条件

- Linux 节点启用 FUSE 并可访问 `/dev/fuse`。示例只在 Orbit 工作负载上使用特权容器，禁用自动挂载 ServiceAccount 令牌，不使用 hostPath、hostPID、hostNetwork 或双向挂载传播。启动器完成本机准备后降权，使用非 root 用户访问 NAS 与挂载 FUSE。Orbit、Git 和迁移进程启用 no-new-privileges。
- NAS 须支持 POSIX 权限、文件锁、硬链接、原子重命名和常规 Git 文件操作。多节点要验证锁确实跨节点生效。保持单副本，禁止横向扩容，禁止两个工作负载共用密文目录。不要使用禁用锁的挂载选项。
- 下面的两个 PVC 必须对应**不同且互不嵌套**的目录。旧 PVC 例名为 `orbit-legacy`，根部应有 `.localgit-v1`、`accounts`、`repos`。如果旧路径是卷内子目录，在迁移 Job 的 `legacy` 挂载加上实际的 `subPath`。新 PVC 例名为 `orbit-encrypted`，请在自己的 NAS 存储类中创建，预留加密和 Git 打包空间。
- 默认 UID 和 GID 为 10001。旧数据须对该用户可读，新卷须允许该用户创建文件、加锁和重命名。若原部署使用其他非 root UID/GID，在 Job 和 Deployment 的容器中一致设置 `ORBIT_UID` 和 `ORBIT_GID`。不要放开整个 NAS 的 root 权限，也不要把数据目录改为全员可读。
- 限制 Secret 的读取权限、创建 Pod 的权限、容器 exec 和节点管理员权限。启用集群 Secret 的静态加密，确认 etcd 备份、日志、快照和密钥备份不会写入同一可读共享。详见 [Kubernetes Secret 最佳实践](https://kubernetes.io/docs/concepts/security/secrets-good-practices/)。

## 2. 构建镜像与创建密钥

从源码构建时，在项目根目录运行。将示例地址、架构和命名空间替换为实际值。部署包用户也可按包内说明使用预编译程序构建。

```sh
IMAGE=registry.example.com/team/orbit-nas:encrypted-1
NS=orbit
./deploy/nas/build-image.sh "$IMAGE" amd64
docker push "$IMAGE"
```

支持 `amd64`、`arm64`。若在多架构集群使用单架构镜像，务必给两个工作负载都指定对应的 `kubernetes.io/arch`。生产部署应固定到已验证的镜像摘要。

在可信管理机上选择一个**不在 NAS、共享或同步目录内**的密钥保存位置。仅全新初始化或首次迁移时生成一次。先独立备份密钥，恢复已有密文必须使用原密钥及原卷内的 `gocryptfs.conf`，丢失其中之一不能通过重置网页密码恢复。

```sh
KEY=/secure/offline/orbit-nas.key
(umask 077 && set -C && openssl rand -hex 32 > "$KEY") &&
  kubectl -n "$NS" create secret generic orbit-nas-key --from-file=password="$KEY"
```

Secret 文件必须是 64 个十六进制字符，可带一个结尾换行。已有密文卷切勿重新生成密钥。不要将密钥写进 YAML 或作为参数值传递。

## 3. 停服迁移

1. 首先限制旧共享的访问，正常停止旧服务及其他写入者。制作受保护的离线备份并确认可恢复。旧数据若有中断的目录变更，先用原版启动恢复并正常关停。
2. 在 `deploy/nas/k8s/migrate.yaml` 和 `deploy/nas/k8s/deployment.yaml` 填入镜像、实际 PVC、Secret 名及所需 UID/GID。不要同时启动两个工作负载。
3. 只提交迁移 Job。Job 拒绝可写旧卷、已存在的新仓库和未完成的导入。它只读取 Orbit 的持久数据，跳过临时 staging，不执行仓库代码。转换写入新卷的 `.pending` 密文目录，并在卸载后只读重挂，逐文件比较路径、类型、执行标记、大小和 SHA-256。一致后才将目录改名为 `store`。

```sh
kubectl -n "$NS" apply -f deploy/nas/k8s/migrate.yaml
kubectl -n "$NS" wait --for=condition=complete job/orbit-nas-migrate --timeout=24h
kubectl -n "$NS" logs job/orbit-nas-migrate
```

确认 Job 成功并看到 `verified encrypted store ready` 后，才执行下一步。超时先查 Job 状态，不能假设失败。中断时旧数据不变，未完成的 `.pending` 不会作为有效仓库启动。检查原因后保留失败现场，选择另一个空目录重新迁移。若已经有 `store`，先使用下面的只读验证流程。不要覆盖原卷。

全新空站可以复制 Job 清单，改用新名字和 `args: ["init"]`，移除 legacy 卷及对应挂载。**已有数据不能用 init 升级。** 完成首次管理员注册后再开放用户访问。

## 4. 启动与验收

```sh
kubectl -n "$NS" apply -k deploy/nas/k8s
kubectl -n "$NS" rollout status deployment/orbit-nas
kubectl -n "$NS" port-forward deployment/orbit-nas 8080:8080
```

程序继续只监听 Pod 内的 `127.0.0.1:8080`。可通过本机端口转发验收，若已有反向代理，应保留同 Pod 的代理、原有 Host 和访问控制。示例不创建对公网开放的 Service。

- 用原账号登录，核对仓库、历史、发布和协作者。用测试仓库推送一次，重启后克隆，检查提交 SHA 和 `git fsck --full`。
- 在服务运行和停止时都直接查看新 NAS 目录。可以看到 `.orbit.lock`、`store/gocryptfs.conf`、`gocryptfs.diriv` 及编码后的名字，不应出现 `accounts`、`state.json`、仓库名、提交说明或源文件名。Git 压缩本身不能替代这项检查。
- **旧卷、旧快照、离线备份和已有克隆仍可能是明文。** 在确认新卷和独立备份可恢复后，按实际保留策略移出可读共享或清理旧副本。只卸载 PVC 不会清除 NAS 上的原文件。回退前先停止新服务，评估切换后新增的写入，避免历史分叉。
- 备份时正常停服，复制整个密文目录和隐藏配置，独立保存 Secret。恢复时将密文副本挂到新的专用 PVC。可复制迁移 Job、改名、移除 legacy 卷及挂载并改为 `args: ["verify"]`，运行只读遍历后再启动。不要将普通 `backup` 的明文输出存到可读 NAS 目录。

## 边界

[gocryptfs 正向加密](https://nuetzlich.net/gocryptfs/forward_mode_crypto/)加密内容和名称，底层仍能观察文件数量、目录层级、近似大小、时间和变化频率。该模式防范直接读取 NAS 的人，不承诺抵挡拥有 Pod、节点或密钥控制权的人，也无法防止有写权限的人删除或回滚密文。丢失挂载会停止服务，缺密钥、错密钥、空卷和明文名称配置均拒绝启动。

## 在独立测试机上验证

以下命令只使用一次性内存卷，容器断网，不映射主机目录。不要把测试脚本直接放进生产容器运行。脚本会初始化合成数据，核对迁移、拒绝错密钥、匿名访问、写锁、推送、重启和底层目录，并在最后模拟测试用 FUSE 进程退出。

```sh
docker run --rm --pull=never --network=none --read-only \
  --cap-add=SYS_ADMIN --device=/dev/fuse \
  --tmpfs /nas:rw --tmpfs /legacy:rw --tmpfs /run/orbit-key:rw \
  --tmpfs /run/orbit:rw --tmpfs /tmp:rw,exec \
  --entrypoint /bin/bash -i "$IMAGE" -se < deploy/nas/test-linux.sh
```
