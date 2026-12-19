package main

import (
	"flag"
	"fmt"
	"os"

	"ai-drama-studio-server/internal/skills"
)

func main() {
	root := flag.String("reviewed-root", "", "absolute path to a reviewed Wails Skill source directory")
	out := flag.String("output", "", "absolute path to a new preview output directory")
	flag.Parse()
	if flag.NArg() != 0 || *root == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	n, err := skills.StageWailsPreviews(*root, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("已准备 %d 张分类封面；未修改数据库或发布配置。\n", n)
}
