# 输入聊天消息
#     ↓
# 计算 token 数量
#     ↓
# 返回 token 数



# 从 nuxt 框架中导入：
# route   -> 用于定义 HTTP 路由
# logger  -> 日志记录器
# Request -> 请求对象类型

from nuxt import route, logger, Request

# 导入参数校验相关工具
# fields   -> 定义字段类型
# use_args -> 自动解析和校验请求参数
from nuxt.repositorys.validation import fields, use_args

# traceback 用于打印完整异常堆栈
import traceback

# OpenAI 官方 tokenizer 库
# 用于计算文本会被切分成多少 token
import tiktoken

# 缓存 encoding（编码器）
encoding_cache = {}


# 支持计算 token 的模型集合
#
# set 的查找效率比 list 更高（O(1)）s
support_models = set(["glm-4-flash",
                      "gpt-3.5-turbo-0301",
                      "gpt-3.5-turbo",
                      "gpt-3.5-turbo-16k",
                      "gpt-4",
                      "gpt-4-32k"])

# 定义 HTTP POST 接口
#
# URL 示例：
# POST /tokenizer/gpt-3.5-turbo
#
# <str:model_name> 表示动态路径参数
# model_name 会自动传给函数参数
@route("/tokenizer/<str:model_name>", methods=["POST"])

# 自动解析 JSON 参数并校验
#
# 要求请求体中必须包含：
# {
#     "role": "...",
#     "content": "...",
#     "name": "..."   # 可选
# }
#
# location="json" 表示从 JSON 请求体中取参数
@use_args({
    "role": fields.Str(required=True),
    "content": fields.Str(required=True),
    "name": fields.Str(required=False)
}, location="json")

def get_num_tokens(req: Request, message: dict, model_name: str):
    try:
        return {
            "code": 200,
            "num_tokens": num_tokens_from_messages([message], model=model_name)
        }
    except Exception as e:
        logger.error(traceback.format_exc())
        return {
            "code": 500,
            "msg": "{}".format(e)
        }


def num_tokens_from_messages(messages, model="gpt-3.5-turbo"):
    """Returns the number of tokens used by a list of messages."""
    encoding = None
    if model in encoding_cache:
        encoding = encoding_cache.get(model)
    else:
        try:
            encoding = tiktoken.encoding_for_model(model)
        except KeyError:
            encoding = tiktoken.get_encoding("cl100k_base")
        encoding_cache[model] = encoding
    if model in support_models:  # note: future models may deviate from this
        num_tokens = 0
        for message in messages:
            num_tokens += 4  # every message follows <im_start>{role/name}\n{content}<im_end>\n
            for key, value in message.items():
                num_tokens += len(encoding.encode(value))   #代码真正的核心
                if key == "name":  # if there's a name, the role is omitted
                    num_tokens += -1  # role is always required and always 1 token
        num_tokens += 3  # every reply is primed with <im_start>assistant
        return num_tokens
    else:
        raise NotImplementedError(f"""num_tokens_from_messages() is not presently implemented for model {model}.
See https://github.com/openai/openai-python/blob/main/chatml.md for information on how messages are converted to tokens.""")
