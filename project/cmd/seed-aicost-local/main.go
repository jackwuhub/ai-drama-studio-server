// seed-aicost-local configures explicitly approved AICost offerings in the
// native local development database. It never performs model-generation calls.
// Dry-run by default; the root operator must pass --apply and --operator.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	dbName = "studio_dev"
	dbPort = "55433"
)

type seed struct {
	id, protocol string
	rule pricing.Rule
	cap modeltemplate.Capability
	mapping *channelmap.Config
}

func main() {
	var operator string
	url := os.Getenv("DATABASE_URL")
	var apply, publish bool
	flag.StringVar(&operator, "operator", "", "active operator UUID used for audit ownership (required with --apply)")
	flag.BoolVar(&apply, "apply", false, "write the approved configurations (otherwise read-only plan only)")
	flag.BoolVar(&publish, "publish", false, "publish newly created models after configuring; requires --apply")
	flag.Parse()
	if flag.NArg() != 0 || url == "" || publish && !apply {
		fatal("usage: DATABASE_URL=... seed-aicost-local --operator UUID [--apply [--publish]]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil || !safeURL(cfg) {
		fatal("refusing database target: require PostgreSQL studio_dev, TCP loopback host, port 55433")
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil { fatal("database connection failed") }
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil { fatal("database connection failed") }
	if err := preflight(ctx, pool, operator, apply); err != nil { fatal(err.Error()) }

	for _, item := range seeds() {
		var exists bool
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.model_offerings WHERE channel_scope=$1 AND upstream_model_id=$2 AND status<>'retired')`, models.AICostCatalogScope, item.id).Scan(&exists)
		if err != nil { fatal("existing model preflight failed") }
		if exists { fmt.Printf("SKIP existing operator configuration: %s (no changes)\n", item.id); continue }
		fmt.Printf("%s %s protocol=%s unit=%s price=%s\n", map[bool]string{true:"CREATE", false:"PLAN"}[apply], item.id, item.protocol, item.rule.Unit, priceLabel(item.rule))
		if !apply { continue }
		inputMarkup := "0"
		t := modeltemplate.Template{SchemaVersion:modeltemplate.SchemaVersion, PlatformOwned:true, Capabilities:[]modeltemplate.Capability{item.cap}}
		t.ChannelMapping = item.mapping
		created, err := modeltemplate.New(pool).XiaoxiaoOnly().CreateOperatorModel(ctx, models.NewCatalogStore(pool), operator, models.AICostCatalogScope,
			modeltemplate.CreateOperatorModelInput{ModelID:item.id, RequestProtocol:item.protocol, PriceMode:models.AICostPlatformManualPrice, PricingRule:&item.rule, MarkupPercent:&inputMarkup, Template:t})
		if err != nil { fatal("operator model creation failed for " + item.id) }
		if publish {
			if err := models.NewCatalogStore(pool).SetOperatorAICostOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil { fatal("publish failed for " + item.id) }
			fmt.Printf("PUBLISHED %s\n", item.id)
		} else { fmt.Printf("SAVED UNPUBLISHED %s\n", item.id) }
	}
}

func safeURL(cfg *pgxpool.Config) bool {
	if cfg == nil || cfg.ConnConfig.Database != dbName || cfg.ConnConfig.Port != 55433 || len(cfg.ConnConfig.Fallbacks) != 0 { return false }
	host := strings.Trim(cfg.ConnConfig.Host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func preflight(ctx context.Context, pool *pgxpool.Pool, operator string, apply bool) error {
	var db string
	var port string
	var addr string
	var recovery bool
	var latest int64
	err := pool.QueryRow(ctx, `SELECT current_database(),current_setting('port'),host(inet_server_addr()),pg_is_in_recovery(),(SELECT max(version) FROM public.schema_migrations)`).Scan(&db,&port,&addr,&recovery,&latest)
	if err != nil { return errors.New("refusing database: local schema safety preflight failed") }
	if db != dbName || port != dbPort || addr == "" || !net.ParseIP(addr).IsLoopback() || recovery || latest < 145 {
		return fmt.Errorf("refusing database: safety check mismatch (database=%t port=%t loopback=%t recovery=%t migration145=%t)", db == dbName, port == dbPort, addr != "" && net.ParseIP(addr).IsLoopback(), recovery, latest >= 145)
	}
	if apply {
		if operator == "" { return errors.New("--operator is required with --apply") }
		var valid bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE id=$1 AND status='active')`, operator).Scan(&valid); err != nil || !valid {
			return errors.New("operator must be an existing active local operator UUID")
		}
	} else if operator != "" {
		var valid bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE id=$1 AND status='active')`, operator).Scan(&valid); err != nil || !valid { return errors.New("operator must be an existing active local operator UUID") }
	}
	return nil
}

func seeds() []seed {
	text := func(name string) modeltemplate.Field { return modeltemplate.Field{Name:name, Label:name, Type:"text", Required:true} }
	prompt := text("prompt")
	duration := modeltemplate.Field{Name:"duration_seconds", Label:"时长（秒）", Type:"integer", Required:true, Minimum:floatPtr(4), Maximum:floatPtr(4)}
	resolution := modeltemplate.Field{Name:"resolution", Label:"分辨率", Type:"enum", Required:true, Options:[]string{"720p"}}
	imageSize := modeltemplate.Field{Name:"size", Label:"尺寸", Type:"enum", Required:true, Options:[]string{"1024x1024"}}
	refImage := modeltemplate.MediaInput{Name:"images", Label:"参考图片", Required:true, MaxCount:1, MaxBytes:8<<20, MIMETypes:[]string{"image/png","image/jpeg","image/webp"}}
	videoMapping := func() *channelmap.Config { return &channelmap.Config{Version:1, Request:map[string]string{"duration_seconds":"seconds", "resolution":"resolution", "prompt":"prompt", "images":"reference_images"}, SubmitPath:"/v1/videos", TaskPath:"/v1/videos/{id}", Submit:map[string]string{"id":"/id","status":"/status","progress":"/progress"}, Task:map[string]string{"id":"/id","status":"/status","progress":"/progress","video_url":"/video_url"}} }
	return []seed{
		{id:"glm-5.3-flash", protocol:"openai_chat", rule:pricing.Rule{Unit:pricing.Token, Per1000000Input:"0.8", Per1000000Output:"2.8"}, cap:modeltemplate.Capability{ID:"text_chat", Label:"文本对话", Adapter:"openai_chat", Parameters:[]modeltemplate.Field{prompt}, Inputs:[]modeltemplate.MediaInput{}, Rules:[]modeltemplate.Rule{}}},
		{id:"gpt-image-2", protocol:"openai_images", rule:pricing.Rule{Unit:pricing.Request, PerRequest:"0.445"}, cap:modeltemplate.Capability{ID:"image_generation", Label:"图片生成", Adapter:"openai_image", Parameters:[]modeltemplate.Field{prompt,imageSize,modeltemplate.Field{Name:"quality",Label:"质量",Type:"enum",Options:[]string{"auto","low","medium","high"}},modeltemplate.Field{Name:"count",Label:"张数",Type:"integer",Minimum:floatPtr(1),Maximum:floatPtr(1)},modeltemplate.Field{Name:"output_format",Label:"输出格式",Type:"enum",Options:[]string{"png","jpeg","webp"}}}, Inputs:[]modeltemplate.MediaInput{}, Rules:[]modeltemplate.Rule{}}, mapping:&channelmap.Config{Version:1, Request:map[string]string{"count":"n"}}},
		{id:"gpt-image-2.5-sunburst", protocol:"openai_image_edit", rule:pricing.Rule{Unit:pricing.Request, PerRequest:"0.5"}, cap:modeltemplate.Capability{ID:"image_edit", Label:"图片编辑", Adapter:"openai_image", Parameters:[]modeltemplate.Field{prompt,imageSize}, Inputs:[]modeltemplate.MediaInput{{Name:"images", Label:"参考图片", Required:true, MaxCount:1, MaxBytes:8<<20, MIMETypes:[]string{"image/png","image/jpeg","image/webp"}}}, Rules:[]modeltemplate.Rule{}}},
		{id:"muse-2", protocol:"openai_videos", rule:pricing.Rule{Unit:pricing.Second, PerSecond:"0.06"}, cap:modeltemplate.Capability{ID:"video_generation", Label:"文生视频", Adapter:"aicost_video", Parameters:[]modeltemplate.Field{prompt,resolution,duration}, Inputs:[]modeltemplate.MediaInput{}, Rules:[]modeltemplate.Rule{}}, mapping:videoMapping()},
		{id:"seedance2.6-aa-flash-720p", protocol:"openai_videos", rule:pricing.Rule{Unit:pricing.Second, PerSecond:"0.083"}, cap:modeltemplate.Capability{ID:"video_generation", Label:"图生视频", Adapter:"aicost_video", Parameters:[]modeltemplate.Field{prompt,resolution,duration}, Inputs:[]modeltemplate.MediaInput{refImage}, Rules:[]modeltemplate.Rule{}}, mapping:videoMapping()},
	}
}

func priceLabel(r pricing.Rule) string {
	switch r.Unit { case pricing.Token: return r.Per1000000Input+" input, "+r.Per1000000Output+" output per 1M"; case pricing.Request: return r.PerRequest+" per request"; case pricing.Second: return r.PerSecond+" per second" }
	return "invalid"
}
func floatPtr(v float64) *float64 { return &v }
func fatal(message string) { fmt.Fprintln(os.Stderr, "seed-aicost-local:", message); os.Exit(1) }
