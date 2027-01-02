# 禹创工坊字字动画插件

此目录包含图片和视频插件源码，以及 Windows x64 一键安装程序的构建工具。插件调用禹创平台 Key 接口，默认地址为 `https://api.yuchuangworks.com`，可在插件设置中修改。

## 安装

运行 `YuChuang-TypeTale-Setup.exe` 前先关闭字字动画。安装器在常见目录和 Windows 卸载登记中查找宿主。未找到或找到多个版本时，选择对应的 `字字动画.exe`。

安装目标为宿主根目录下的以下两个文件夹。

- `_internal/plugins/image_plugins/yuchuang_image`
- `_internal/plugins/video_plugins/yuchuang_video`

已有同名目录会备份至宿主根目录的 `.yuchuang-plugin-backup`。宿主 `user_resources` 中的配置不变。没有目录写入权限时，可将宿主放到有写入权限的位置或以管理员身份运行安装器。安装完成后重启字字动画，在图片和视频模型管理的「自定义插件」中分别选择禹创插件，填写平台 Key，点击「刷新可用模型」并选择模型。

也可将插件 ZIP 内的两个分类目录复制到宿主的 `_internal/plugins`，保持目录层级。

## 接口与任务

- 模型列表使用 `GET /v1/models`，按图片或视频端点筛选。
- 文生图使用 `POST /v1/images/generations`，图生图使用 multipart `POST /v1/images/edits`。
- 视频使用 `POST /v1/videos`。带参考素材时按模型公布的 `api[].video_uploads` 选择上传字段。
- 使用 `GET /v1/generations/{id}` 查询原任务，完成后从 `result.outputs[].url` 下载。下载地址不携带平台 Key。
- 每个输出目录下的 `.yuchuang-tasks` 保存任务标识和请求摘要，不保存 Key 或提示词。相同任务再次执行时继续查询；提交结果未知时停止自动提交，请先在禹创工作台核对。重新生成应使用宿主的新生成轮次。
- 图片和视频可能产生费用。插件不会在提交超时后自动重新发起生成请求。

## 构建与验证

需要 Python 3 和 Go。运行以下命令构建两个产物。

```sh
python3 integrations/typetale/build.py --out .local/typetale
python3 -m unittest discover -s integrations/typetale/tests -v
cd integrations/typetale/installer
GO111MODULE=off go test install.go install_test.go
```

插件根据字字动画官方 Windows 9.1.93 包中的示例入口和设置 SDK 独立实现。官方 GitHub 仓库提供文档和语言包，未包含宿主加载器源码。未将宿主或其他平台的插件代码打包。离线模拟验证不能替代 Windows 宿主加载和真实付费生成验收。
