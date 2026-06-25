import json
import os
import urllib.request


class ExtractiveLLM:
    """Safe local fallback: answers only from retrieved context."""

    def answer(self, question, contexts):
        if not contexts:
            return "没有在知识库中找到足够相关的内容。"

        lines = [
            "根据知识库检索结果，最相关的信息是：",
            contexts[0]["answer"],
        ]

        if len(contexts) > 1:
            lines.append("可参考的补充信息：")
            for item in contexts[1:3]:
                lines.append(f"- {item['answer']}")

        return "\n".join(lines)


class OpenAICompatibleChat:
    def __init__(self, url, model, api_key=None, timeout=60):
        self.url = url.rstrip("/")
        self.model = model
        self.api_key = api_key
        self.timeout = timeout

    def answer(self, question, contexts):
        context_text = "\n\n".join(
            f"[{i + 1}] score={item['score']:.4f} key={item['key']}\n{item['answer']}"
            for i, item in enumerate(contexts)
        )
        messages = [
            {
                "role": "system",
                "content": "你是企业知识库助手。只根据给定上下文回答；如果上下文不足，明确说明不足。",
            },
            {
                "role": "user",
                "content": f"问题：{question}\n\n上下文：\n{context_text}",
            },
        ]
        payload = json.dumps({"model": self.model, "messages": messages}).encode("utf-8")
        req = urllib.request.Request(
            self.url,
            data=payload,
            headers={
                "Content-Type": "application/json",
                **({"Authorization": f"Bearer {self.api_key}"} if self.api_key else {}),
            },
            method="POST",
        )

        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            data = json.loads(resp.read().decode("utf-8"))

        return data["choices"][0]["message"]["content"]


def llm_from_env():
    url = os.getenv("AGENT_CHAT_URL")
    model = os.getenv("AGENT_CHAT_MODEL", "gpt-4.1-mini")
    api_key = os.getenv("OPENAI_API_KEY")

    if url:
        return OpenAICompatibleChat(url=url, model=model, api_key=api_key)

    return ExtractiveLLM()
