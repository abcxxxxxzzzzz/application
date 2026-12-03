package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/elastic/go-elasticsearch/v9"
)

const (
	ES_ADDR = "http://8.217.139.111"
	ES_PORT = 9200
	ES_USER = "elastic"
	ES_PASS = "elastic@Q123.."
)

func main() {
	log.Println("🔄 正在连接 Elasticsearch...")

	// 1. 配置 ES 连接参数
	opts := []elasticsearch.Option{
		elasticsearch.WithAddresses(fmt.Sprintf("%s:%d", ES_ADDR, ES_PORT)),
	}

	// 如果不设置账户密码
	if ES_USER != "" {
		opts = append(opts, elasticsearch.WithBasicAuth(ES_USER, ES_PASS))
	}

	// 2. 创建 ES 客户端
	es, err := elasticsearch.New(opts...)
	if err != nil { log.Fatalf("❌ ES 客户端初始化失败: %v", err) }

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()


	// 3. 测试连接（获取 ES 服务端信息）
	res, err := es.Info(es.Info.WithContext(ctx))
	if err != nil { log.Fatalf("❌ 无法连接到 ES，请检查地址或密码: %v", err) }

	defer res.Body.Close()

	if res.IsError() { log.Fatalf("❌ ES 返回错误: %s", res.Status()) }

	log.Println("✅ ES 连接成功！")



	// 4. 🚀 动态计算时间：获取当前时间和 1 小时前的时间
	now := time.Now().UTC()
	oneHourAgo := now.Add(-1 * time.Hour)

	// 转换为 ES 认识的 ISO 8601 标准字符串格式
	nowStr := now.Format(time.RFC3339)
	oneHourAgoStr := oneHourAgo.Format(time.RFC3339)

	log.Printf("🕒 设定查询时间范围: 从 %s 到 %s (最近 1 小时)", oneHourAgoStr, nowStr)

	
	// 4. 编写最基础的 ES 查询体（JSON 语法）
	// 这里结合了 status=400 并且 @timestamp 在最近 1 小时内
	queryBody := fmt.Sprintf(`{
		"query": {
			"bool": {
				"must": [
					{ "term": { "status": 400 } }
				],
				"filter": [
					{
						"range": {
							"@timestamp": {
								"gte": "%s",
								"lte": "%s"
							}
						}
					}
				]
			}
		},
		"size": 1,
		"sort": [
			{ "@timestamp": { "order": "desc" } }
		]
	}`, oneHourAgoStr, nowStr)

	// 5. 执行查询（查询 nginx-logs-* 索引）
	searchRes, err := es.Search(
    es.Search.WithContext(ctx),
    es.Search.WithIndex("exc20c1-front-*"),
    es.Search.WithBody(strings.NewReader(queryBody)),
	)


	if err != nil { log.Fatalf("❌ ES 查询执行失败: %v", err) }
	
	defer searchRes.Body.Close()



	// 7. 解析返回的 JSON 结果
	var rawResult map[string]interface{}
	if err := json.NewDecoder(searchRes.Body).Decode(&rawResult); err != nil {
		log.Fatalf("❌ 解析 JSON 失败: %v", err)
	}

	// 8. 提取并打印
	hitsRoot, ok := rawResult["hits"].(map[string]interface{})
	if !ok {
		log.Println("ℹ️ 未找到符合条件的 hits 字段")
		return
	}

	hitsArray, ok := hitsRoot["hits"].([]interface{})
	if !ok || len(hitsArray) == 0 {
		// 💡 提示：最近一小时如果没有 400 报错，属于正常业务状态，可以尝试改成 200 看看能不能查到正常日志
		log.Println("ℹ️ 最近 1 小时内没有状态码为 400 的日志记录。")
		return
	}

	firstHit := hitsArray[0].(map[string]interface{}) // 或者是 hitsArray[0]
	sourceData := firstHit["_source"]

	prettyJSON, _ := json.MarshalIndent(sourceData, "", "  ")
	fmt.Println("\n🎉 【成功查到最近 1 小时内的一条日志】内容如下：")
	fmt.Println(string(prettyJSON))

	
}
