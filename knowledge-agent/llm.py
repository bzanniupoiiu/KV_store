import json
import os
import urllib.request


DEFAULT_DEEPSEEK_URL = "https://api.deepseek.com/chat/completions"
DEFAULT_DEEPSEEK_MODEL = "deepseek-v4-flash"


class DeepSeekChat:
    def __init__(self, api_key, url=DEFAULT_DEEPSEEK_URL,
                 model=DEFAULT_DEEPSEEK_MODEL, timeout=120):
        if not api_key:
            raise RuntimeError("DEEPSEEK_API_KEY is empty")
        self.api_key = api_key
        self.url = url
        self.model = model
        self.timeout = int(timeout)

    def answer(self, question, contexts):
        if not contexts:
            raise ValueError("DeepSeek must not be called without paper evidence")
        evidence = "\n\n".join(
            f"[{item['citation_id']}] 论文：{item['paper_title']}\n"
            f"章节：{item['section']}；页码：{item.get('page_start') or '未知'}\n"
            f"原文：{item['text']}"
            for item in contexts
        )
        messages = [
            {
                "role": "system",
                "content": (
                    "你是严谨的科研助手。只能依据用户提供的论文证据回答。"
                    "每个事实结论必须使用 [E1] 形式引用；证据没有说明的内容不得猜测。"
                ),
            },
            {"role": "user", "content": f"问题：{question}\n\n论文证据：\n{evidence}"},
        ]
        payload = json.dumps({
            "model": self.model,
            "messages": messages,
            "temperature": 0.1,
            "stream": False,
        }).encode("utf-8")
        request = urllib.request.Request(
            self.url,
            data=payload,
            headers={
                "Authorization": f"Bearer {self.api_key}",
                "Content-Type": "application/json",
            },
            method="POST",
        )
        with urllib.request.urlopen(request, timeout=self.timeout) as response:
            body = json.loads(response.read().decode("utf-8"))
        return body["choices"][0]["message"]["content"]


def llm_from_env(required=False):
    api_key = os.getenv("DEEPSEEK_API_KEY", "").strip()
    if not api_key and not required:
        return None
    return DeepSeekChat(
        api_key=api_key,
        url=os.getenv("DEEPSEEK_CHAT_URL", DEFAULT_DEEPSEEK_URL),
        model=os.getenv("DEEPSEEK_MODEL", DEFAULT_DEEPSEEK_MODEL),
    )
