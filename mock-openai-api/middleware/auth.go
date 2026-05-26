package middleware


// 这段代码是一个“安检门”，用来保护你的网站或接口，防止别人随便乱用。
// 保安的工作就是检查每个人手里的入场凭证（也就是 Authorization 请求头）。
// 这个凭证必须是一个特定格式的字符串，比如 Bearer 123456。
// 会所老板（配置文件 config）早就定好了正确的凭证，比如正确的就是 Bearer abc123。
// 保安拦下一个人，看他手里有没有叫 Authorization 的凭证；
// 拿这个凭证跟老板提前设置的密码（cnf.Http.AccessToken）去比对；


import (
	"fmt"
	"github.com/gin-gonic/gin"
	"mock-openai-api/pkg/config"
	"net/http"
)
// Auth 返回一个 Gin 中间件函数，用于对请求进行 Bearer Token 鉴权。
// 该中间件会从请求头中读取 Authorization 字段，并与配置文件中预设的 AccessToken 进行比较。
// 若匹配则放行请求，否则返回 HTTP 401 Unauthorized 并中断后续处理。
func Auth() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		cnf := config.GetConfig()
		authorization := ctx.Request.Header.Get("Authorization")
		confAuthorization := fmt.Sprintf("Bearer %s", cnf.Http.AccessToken)
		if authorization != confAuthorization {
			ctx.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		ctx.Next()
	}
}
