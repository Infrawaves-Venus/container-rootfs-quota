# 启用 ext4 Project Quota（根文件系统）

[English](enable-ext4-project-quota.md) | 简体中文

## 背景

container-rootfs-quota 需要文件系统支持 project quota 来为容器 rootfs 目录设置磁盘配额。ext4 从 Linux 4.5+ 开始支持 project quota，但需要手动开启文件系统 feature flag。

由于根文件系统在运行时无法卸载，`tune2fs -O project,quota` 会报错 "The quota feature may only be changed when the filesystem is unmounted"，因此需要通过 LiveCD 在文件系统未挂载时操作。

## 前置条件

- Linux 内核 >= 4.5
- ext4 文件系统
- LiveCD / LiveUSB 启动介质（Ubuntu Server ISO 即可）
- 如为远程服务器，需有 IPMI/iLO/VNC 等带外管理访问能力

## 操作步骤

### 1. 修改 /etc/fstab（正常系统中操作）

在根分区挂载选项中加入 `prjquota`：

```
# 修改前
/dev/mapper/ubuntu--vg-ubuntu--lv / ext4 defaults 0 1

# 修改后
/dev/mapper/ubuntu--vg-ubuntu--lv / ext4 defaults,prjquota 0 1
```

> **警告：** 此时不要重启！文件系统尚未开启 quota feature，带 prjquota 挂载会导致根分区变为只读。

### 2. 通过 LiveCD 启动

将机器设置为从 LiveCD/LiveUSB 启动，进入 Live 环境。

### 3. 激活 LVM（如适用）

```bash
sudo apt install lvm2 -y   # LiveCD 环境可能未预装
sudo vgchange -ay
```

确认 LV 可见：

```bash
sudo lvs
```

### 4. 开启 project quota feature

```bash
sudo tune2fs -O project,quota /dev/mapper/ubuntu--vg-ubuntu--lv
```

### 5. 确认 feature 已开启

```bash
sudo tune2fs -l /dev/mapper/ubuntu--vg-ubuntu--lv | grep -i feature
```

输出应包含 `project` 和 `quota`。

### 6. 重启回正常系统

```bash
sudo reboot
```

移除 LiveCD 启动介质，从硬盘正常启动。

### 7. 验证

```bash
# 确认挂载选项包含 prjquota
mount | grep ' / '
# 预期: /dev/mapper/ubuntu--vg-ubuntu--lv on / type ext4 (rw,relatime,prjquota)

# 确认 quota 状态
repquota -Ps /
```

## 验证 quota 功能

```bash
# 创建测试目录
mkdir -p /tmp/quota-test

# 设置 project ID（需要 root）
# 使用 ext4test 工具或等效命令
./ext4test -dev /dev/dm-0 -dir /tmp/quota-test -projid 200 -size 10485760

# 用非 root 用户测试写入（root 用户拥有 CAP_SYS_RESOURCE，不受 quota 限制）
chmod 777 /tmp/quota-test
su - testuser -c "dd if=/dev/zero of=/tmp/quota-test/bigfile bs=1M count=20"
# 预期: 写入约 10MB 后报 "Disk quota exceeded"

# 清理
rm -rf /tmp/quota-test
```

## 注意事项

1. **root 用户不受限制：** ext4 的 VFS quota 对拥有 `CAP_SYS_RESOURCE` 的进程（即 root）不强制执行 hard limit。Kubernetes 容器内进程通常不具备该能力，因此生产环境中 quota 正常生效。

2. **与 xfs 的区别：**
   - xfs project quota 的 hard limit 对 root 也强制执行
   - ext4 使用标准 `quotactl`（`Q_SETQUOTA`/`Q_GETQUOTA`），xfs 使用 XFS 专用接口（`Q_XSETQLIM`/`Q_XGETQUOTA`）
   - ext4 quota block 大小为 1024 字节，xfs 为 512 字节

3. **设备路径：** `quotactl` 需要块设备路径（如 `/dev/dm-0` 或 `/dev/mapper/ubuntu--vg-ubuntu--lv`），两者均可。

4. **回滚方法：** 如需关闭 quota feature，同样需要通过 LiveCD 操作：
   ```bash
   sudo tune2fs -O ^project,^quota /dev/mapper/ubuntu--vg-ubuntu--lv
   ```
   并从 `/etc/fstab` 中移除 `prjquota`。

## 故障恢复

如果误操作导致根分区只读（fstab 配置了 prjquota 但 feature 未开启）：

**方法一：LiveCD 修复**
1. 从 LiveCD 启动
2. 激活 LVM: `sudo vgchange -ay`
3. 挂载根分区: `sudo mount /dev/mapper/ubuntu--vg-ubuntu--lv /mnt`
4. 编辑 fstab 去掉 prjquota: `sudo vi /mnt/etc/fstab`
5. 卸载并重启: `sudo umount /mnt && sudo reboot`

**方法二：只读系统中修复（如果能登录）**
```bash
mount -o remount,rw /
vi /etc/fstab   # 去掉 prjquota
reboot
```
