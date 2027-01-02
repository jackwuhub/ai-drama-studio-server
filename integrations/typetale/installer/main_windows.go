package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

//go:embed payload.zip
var payload []byte

//go:embed discover.ps1
var discover string

//go:embed picker.ps1
var picker string

func message(text, title string, flags uintptr) uintptr {
	t, _ := syscall.UTF16PtrFromString(text)
	h, _ := syscall.UTF16PtrFromString(title)
	proc := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(h)), flags)
	return r
}

func powershell(script string) ([]byte, error) {
	units := utf16.Encode([]rune(script))
	b := make([]byte, len(units)*2)
	for i, v := range units {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Output()
}

func main() {
	const title = "禹创工坊 · 字字动画插件安装"
	var paths []string
	if raw, err := powershell(discover); err == nil {
		_ = json.Unmarshal(raw, &paths)
	}
	var roots []string
	seen := map[string]bool{}
	for _, p := range paths {
		p = filepath.Clean(strings.TrimSpace(p))
		key := strings.ToLower(p)
		if !seen[key] && validHost(p) {
			roots = append(roots, p)
			seen[key] = true
		}
	}
	root := ""
	if len(roots) == 1 {
		root = roots[0]
	} else {
		if len(roots) == 0 {
			message("未自动找到字字动画。请在文件窗口选择字字动画.exe。", title, 0x40)
		} else {
			message("发现多个字字动画目录，请选择要安装的版本。", title, 0x40)
		}
		raw, err := powershell(picker)
		if err != nil || strings.TrimSpace(string(raw)) == "" {
			return
		}
		root = filepath.Dir(strings.TrimSpace(string(raw)))
	}
	if !validHost(root) {
		message("所选目录不是有效的字字动画安装目录。", title, 0x10)
		return
	}
	if message("请先关闭字字动画。\n将安装图片和视频插件到：\n"+root+"\n已有同名插件会先备份。", title, 0x24) != 6 {
		return
	}
	if err := install(root, payload); err != nil {
		message(fmt.Sprintf("安装失败：%v\n若目录没有写入权限，请以管理员身份运行安装程序。", err), title, 0x10)
		os.Exit(1)
	}
	message("安装完成。请重新启动字字动画，在图片和视频模型管理的自定义插件中选择禹创插件，填写平台 Key 并刷新模型。", title, 0x40)
}
