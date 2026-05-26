package proxy

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"openai-api-proxy/pkg/config"
	"openai-api-proxy/pkg/log"
	"strings"

	"github.com/gin-gonic/gin"
)

type Proxy struct {
	upStreamUrl *url.URL
	upStream    *httputil.ReverseProxy//反向代理
}

func NewProxy() *Proxy {
	cnf := config.GetConfig()

	// 智谱的 base_url 是 https://open.bigmodel.cn/api/paas/v4
	// 不要 TrimSuffix("/v1")，否则会把正常路径逻辑搞乱。
	upStreamUrl, err := url.Parse(strings.TrimRight(cnf.Chat.BaseURL, "/"))//上游地址：https://open.bigmodel.cn/api/paas/v4
	if err != nil {
		log.Fatal(err)
	}

	upStream := httputil.NewSingleHostReverseProxy(upStreamUrl)  //Go 标准库提供的反向代理工具,收到请求后，把请求转发到 upStreamUrl


	//POST http://localhost:8084/v1/chat/completions -->> https://open.bigmodel.cn/api/paas/v4/chat/completions
	originDirector := upStream.Director
	upStream.Director = func(req *http.Request) {
		incomingPath := req.URL.Path
		incomingRawQuery := req.URL.RawQuery

		originDirector(req)

		// proxy 对外收到：/v1/chat/completions
		// 智谱上游需要：/api/paas/v4/chat/completions
		// 所以这里去掉 /v1 前缀，只保留 /chat/completions。
		relativePath := strings.TrimPrefix(incomingPath, "/v1")
		if relativePath == "" {
			relativePath = "/"
		}

		req.URL.Scheme = upStreamUrl.Scheme
		req.URL.Host = upStreamUrl.Host
		req.URL.Path = strings.TrimRight(upStreamUrl.Path, "/") + relativePath
		req.URL.RawQuery = incomingRawQuery
		req.Host = upStreamUrl.Host

		log.InfoF(
			"proxy rewrite: incoming=%s base=%s final=%s",
			incomingPath,
			upStreamUrl.String(),
			req.URL.String(),
		)
	}

	upStream.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.ErrorF("proxy error: final_url=%s err=%v", r.URL.String(), err)
		http.Error(w, err.Error(), http.StatusBadGateway)
	}

	return &Proxy{
		upStreamUrl: upStreamUrl,
		upStream:    upStream,
	}
}

func (proxy *Proxy) ChatProxy(ctx *gin.Context) {
	log.InfoF(
		"proxy incoming: method=%s path=%s rawQuery=%s",
		ctx.Request.Method,
		ctx.Request.URL.Path,
		ctx.Request.URL.RawQuery,
	)

	ctx.Request.Host = proxy.upStreamUrl.Host
	proxy.upStream.ServeHTTP(ctx.Writer, ctx.Request) //它不只是“把请求发给智谱”，它还会自动把智谱返回的响应写回给 ai-chat-service。
}


/*--------------openai--------------*/
// package proxy

// import (
// 	"github.com/gin-gonic/gin"
// 	"net/http/httputil"
// 	"net/url"
// 	"openai-api-proxy/pkg/config"
// 	"openai-api-proxy/pkg/log"
// 	"strings"
// )

// type Proxy struct {
// 	upStreamUrl *url.URL
// 	upStream    *httputil.ReverseProxy
// }

// func NewProxy() *Proxy {
// 	cnf := config.GetConfig()
// 	upStreamUrl, err := url.Parse(strings.TrimSuffix(cnf.Chat.BaseURL, "/v1"))
// 	if err != nil {
// 		log.Fatal(err)
// 	}
// 	upStream := httputil.NewSingleHostReverseProxy(upStreamUrl)
// 	return &Proxy{
// 		upStreamUrl: upStreamUrl,
// 		upStream:    upStream,
// 	}
// }

// func (proxy *Proxy) ChatProxy(ctx *gin.Context) {
// 	ctx.Request.Host = proxy.upStreamUrl.Host
// 	proxy.upStream.ServeHTTP(ctx.Writer, ctx.Request)
// }
