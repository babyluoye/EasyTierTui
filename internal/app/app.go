package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/easytier/easytier-tui/internal/easytier"
	"github.com/easytier/easytier-tui/internal/service"
)

// Run starts the interactive EasyTier TUI.
func Run() error {
	store, err := config.DefaultStore()
	if err != nil { return err }
	if err := store.EnsureDirs(); err != nil { return err }
	profiles, err := store.Load()
	if err != nil { return err }
	ui := &ui{store: store, profiles: profiles, manager: service.NewAutoManager(store), in: bufio.NewReader(os.Stdin), out: os.Stdout}
	return ui.loop()
}

type ui struct { store *config.Store; profiles []config.Profile; manager service.Manager; in *bufio.Reader; out io.Writer }

func (u *ui) loop() error {
	for {
		fmt.Fprintln(u.out, "\n=== EasyTier TUI ===")
		fmt.Fprintf(u.out, "数据目录: %s\n服务后端: %s", u.store.Root, u.manager.Backend())
		if version := u.printVersion(); version != "" { fmt.Fprintf(u.out, "\n已安装版本: %s", version) }
		fmt.Fprintln(u.out)
		fmt.Fprintln(u.out, "1. 配置管理")
		fmt.Fprintln(u.out, "2. 下载或更新 EasyTier")
		fmt.Fprintln(u.out, "3. 退出")
		choice := u.ask("请选择")
		switch choice { case "1": if err := u.profileMenu(); err != nil { u.showError(err) }; case "2": u.download(); case "3", "q", "Q": return nil; default: fmt.Fprintln(u.out, "无效选项") }
	}
}

func (u *ui) profileMenu() error {
	for {
		fmt.Fprintln(u.out, "\n--- 配置管理 ---")
		if len(u.profiles) == 0 { fmt.Fprintln(u.out, "还没有配置") } else {
			for i, profile := range u.profiles { status, _ := u.manager.Status(profile.ServiceName()); fmt.Fprintf(u.out, "%d. %-16s %s\n", i+1, profile.Name, statusText(status)) }
		}
		fmt.Fprintln(u.out, "n. 新建配置")
		fmt.Fprintln(u.out, "q. 返回")
		choice := u.ask("选择配置或操作")
		if choice == "q" || choice == "Q" { return nil }
		if choice == "n" || choice == "N" { if err := u.editProfile(nil); err != nil { u.showError(err) }; continue }
		index, err := strconv.Atoi(choice); if err != nil || index < 1 || index > len(u.profiles) { fmt.Fprintln(u.out, "无效选项"); continue }
		if err := u.profileActions(index-1); err != nil { u.showError(err) }
	}
}

func statusText(status service.Status) string {
	if !status.Installed { return "未安装服务" }
	if status.Running { return fmt.Sprintf("运行中 PID=%d", status.PID) }
	return "已停止"
}

func (u *ui) profileActions(index int) error {
	for {
		profile := u.profiles[index]
		status, _ := u.manager.Status(profile.ServiceName())
		fmt.Fprintf(u.out, "\n--- %s ---\n状态: %s\n", profile.Name, statusText(status))
		fmt.Fprintln(u.out, "1. 查看配置")
		fmt.Fprintln(u.out, "2. 编辑配置")
		fmt.Fprintln(u.out, "3. 复制配置")
		fmt.Fprintln(u.out, "4. 安装或更新服务")
		fmt.Fprintln(u.out, "5. 卸载服务")
		fmt.Fprintln(u.out, "6. 启动服务")
		fmt.Fprintln(u.out, "7. 停止服务")
		fmt.Fprintln(u.out, "8. 重启服务")
		fmt.Fprintln(u.out, "9. 开机自启动")
		fmt.Fprintln(u.out, "10. 取消开机自启动")
		fmt.Fprintln(u.out, "11. 查看日志")
		fmt.Fprintln(u.out, "12. 删除配置")
		fmt.Fprintln(u.out, "q. 返回")
		choice := u.ask("请选择")
		switch choice {
		case "1": u.printProfile(profile)
		case "2": if err := u.editProfile(&profile); err != nil { return err }
		case "3": if err := u.copyProfile(profile); err != nil { return err }
		case "4": if err := u.manager.Install(profile, u.store.BinaryPath); err != nil { return err }; fmt.Fprintln(u.out, "服务已安装或更新")
		case "5": if err := u.manager.Uninstall(profile.ServiceName()); err != nil { return err }; fmt.Fprintln(u.out, "服务已卸载")
		case "6": if err := u.manager.Start(profile, u.store.BinaryPath); err != nil { return err }; fmt.Fprintln(u.out, "服务已启动")
		case "7": if err := u.manager.Stop(profile.ServiceName()); err != nil { return err }; fmt.Fprintln(u.out, "服务已停止")
		case "8": if err := u.manager.Restart(profile, u.store.BinaryPath); err != nil { return err }; fmt.Fprintln(u.out, "服务已重启")
		case "9": if err := u.manager.Enable(profile.ServiceName()); err != nil { return err }; fmt.Fprintln(u.out, "已启用开机自启动")
		case "10": if err := u.manager.Disable(profile.ServiceName()); err != nil { return err }; fmt.Fprintln(u.out, "已取消开机自启动")
		case "11": if err := u.printLogs(profile); err != nil { return err }
		case "12": if err := u.deleteProfile(index); err != nil { return err }; return nil
		case "q", "Q": return nil
		default: fmt.Fprintln(u.out, "无效选项")
		}
	}
}

func (u *ui) editProfile(existing *config.Profile) error {
	var profile config.Profile
	if existing != nil { profile = *existing; profile.Listeners = append([]string(nil), existing.Listeners...); profile.Peers = append([]string(nil), existing.Peers...); profile.ExtraArgs = append([]string(nil), existing.ExtraArgs...) }
	fmt.Fprintln(u.out, "\n输入配置项，直接回车保留当前值。名称只允许字母、数字、下划线、点和短横线。")
	if existing == nil {
		profile.Name = strings.TrimSpace(u.ask("名称"))
	} else {
		profile.Name = existing.Name
		fmt.Fprintf(u.out, "名称: %s（配置名称创建后不可修改）\n", profile.Name)
	}
	profile.NetworkName = u.askDefault("网络名称", profile.NetworkName)
	profile.NetworkSecret = u.askDefault("网络密码", profile.NetworkSecret)
	profile.IPv4 = u.askDefault("IPv4 地址", profile.IPv4)
	profile.Hostname = u.askDefault("节点主机名", profile.Hostname)
	profile.InstanceName = u.askDefault("实例名称", profile.InstanceName)
	profile.DevName = u.askDefault("虚拟网卡名称", profile.DevName)
	profile.MTU = u.askDefault("MTU", profile.MTU)
	profile.Listeners = splitCSV(u.askDefault("监听地址，多个地址用逗号分隔", strings.Join(profile.Listeners, ",")))
	profile.Peers = splitCSV(u.askDefault("Peer 地址，多个地址用逗号分隔", strings.Join(profile.Peers, ",")))
	profile.ExtraArgs = splitCSV(u.askDefault("额外参数，按空格分隔", strings.Join(profile.ExtraArgs, " ")))
	if err := config.Validate(profile); err != nil { return err }
	if err := u.store.Upsert(profile); err != nil { return err }
	u.profiles, _ = u.store.Load()
	fmt.Fprintln(u.out, "配置已保存")
	return nil
}

func (u *ui) copyProfile(source config.Profile) error {
	name := u.ask("新配置名称")
	copy := source; copy.Name = strings.TrimSpace(name)
	if err := config.Validate(copy); err != nil { return err }
	if err := u.store.Upsert(copy); err != nil { return err }
	u.profiles, _ = u.store.Load()
	fmt.Fprintln(u.out, "配置已复制")
	return nil
}

func (u *ui) deleteProfile(index int) error {
	profile := u.profiles[index]
	if u.ask(fmt.Sprintf("确认删除 %q？输入 yes 确认", profile.Name)) != "yes" { return nil }
	if status, _ := u.manager.Status(profile.ServiceName()); status.Running { return errors.New("服务正在运行，请先停止服务") }
	if err := u.manager.Uninstall(profile.ServiceName()); err != nil { return err }
	if err := u.store.Delete(profile.Name); err != nil { return err }
	u.profiles, _ = u.store.Load()
	fmt.Fprintln(u.out, "配置已删除")
	return nil
}

func (u *ui) printProfile(profile config.Profile) {
	fmt.Fprintf(u.out, "名称: %s\n网络名称: %s\n网络密码: %s\nIPv4: %s\n主机名: %s\n实例名称: %s\n虚拟网卡: %s\nMTU: %s\n监听: %s\nPeers: %s\n额外参数: %s\n服务名称: %s\n", profile.Name, profile.NetworkName, mask(profile.NetworkSecret), profile.IPv4, profile.Hostname, profile.InstanceName, profile.DevName, profile.MTU, strings.Join(profile.Listeners, ", "), strings.Join(profile.Peers, ", "), strings.Join(profile.ExtraArgs, " "), profile.ServiceName())
}
func (u *ui) printLogs(profile config.Profile) error { logs, err := u.manager.Logs(profile.ServiceName(), 80); if err != nil { return err }; fmt.Fprintln(u.out, logs); return nil }

func (u *ui) download() {
	d := &easytier.Downloader{Store: u.store}
	tag, item, err := d.Latest(); if err != nil { u.showError(err); return }
	fmt.Fprintf(u.out, "发现版本 %s，资源 %s\n", tag, item.Name)
	if u.ask("输入 yes 开始下载") != "yes" { return }
	if err := d.Install(tag, item); err != nil { u.showError(err); return }
	fmt.Fprintf(u.out, "EasyTier 已安装到 %s\n", u.store.BinaryPath)
}

func (u *ui) ask(label string) string { fmt.Fprintf(u.out, "%s: ", label); value, err := u.in.ReadString('\n'); if err != nil && !errors.Is(err, io.EOF) { return "" }; return strings.TrimSpace(value) }
func (u *ui) askDefault(label, current string) string { if current == "" { return u.ask(label) }; value := u.ask(fmt.Sprintf("%s [%s]", label, current)); if value == "" { return current }; return value }
func (u *ui) showError(err error) { fmt.Fprintf(u.out, "错误: %v\n", err) }
func (u *ui) printVersion() string { data, _ := os.ReadFile(filepath.Join(u.store.Root, "version")); return strings.TrimSpace(string(data)) }
func splitCSV(value string) []string { fields := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' }); result := make([]string, 0, len(fields)); for _, field := range fields { if field != "" { result = append(result, field) } }; return result }
func mask(value string) string { if value == "" { return "" }; return strings.Repeat("*", len(value)) }
