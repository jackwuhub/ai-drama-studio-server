# 官网 SEO 与收录

## 静态页面

规范域名为 https://www.yuchuangworks.com 。首页、API 文档、下载中心和四篇创作指南均输出静态 HTML。指南正文与站内链接无需 JavaScript 即可读取。首页的交互动效和下载列表仍使用脚本。

`/robots.txt` 声明站点地图位置，`/sitemap.xml` 列出公开页面。API 和工作台不加入站点地图。页面中的 canonical 指向规范域名。修改公开页面时同步检查站点地图及站内入口。

## 构建与检查

在 `project` 目录运行

```bash
python3 scripts/build_website.py --output /tmp/yuchuang-website
python3 website/tools/check_seo.py /tmp/yuchuang-website
```

发布沿用官网独立发布流程。上线后确认规范域名 HTTPS 可访问，所有站点地图 URL 返回 200，robots 和 sitemap 可读取，且没有额外的 noindex 或拦截规则。检查实际公网证书、重定向和页面响应。

## 提交收录

1. 在 Google Search Console 添加并验证站点所有权。提交完整站点地图地址 https://www.yuchuangworks.com/sitemap.xml ，使用网址检查检查代表性页面。
2. 在百度搜索资源平台添加并验证站点。按平台当前提供的普通收录方式提交公开 URL，若账户支持站点地图提交则提交该地址。平台要求文件或标签验证时，使用平台实际签发的内容配置并验证。
3. 在两个平台定期检查抓取错误、索引状态和提交反馈。收录由搜索引擎决定，提交成功不保证收录或排名。

本地构建不代表已发布或已完成站点所有权验证。验证文件或标签须在拿到站点账号实际签发的内容后配置。
