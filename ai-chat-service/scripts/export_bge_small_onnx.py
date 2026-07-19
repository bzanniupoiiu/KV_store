#!/usr/bin/env python3
"""Export BGE-small with CLS pooling and normalization inside the ONNX graph."""

import argparse
import json
from pathlib import Path


MODEL_NAME = "BAAI/bge-small-zh-v1.5"
QUERY_INSTRUCTION = "为这个句子生成表示以用于检索相关文章："


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", default="models/bge-small-zh-v1.5-onnx")
    args = parser.parse_args()

    import torch
    import torch.nn.functional as functional
    from transformers import AutoModel, AutoTokenizer

    class BGEEmbeddingModel(torch.nn.Module):
        def __init__(self, encoder):
            super().__init__()
            self.encoder = encoder

        def forward(self, input_ids, attention_mask, token_type_ids):
            output = self.encoder(
                input_ids=input_ids,
                attention_mask=attention_mask,
                token_type_ids=token_type_ids,
                return_dict=True,
            )
            cls_embedding = output.last_hidden_state[:, 0]
            return functional.normalize(cls_embedding, p=2, dim=1)

    output = Path(args.output)
    output.mkdir(parents=True, exist_ok=True)
    tokenizer = AutoTokenizer.from_pretrained(MODEL_NAME)
    encoder = AutoModel.from_pretrained(MODEL_NAME).eval()
    model = BGEEmbeddingModel(encoder).eval()
    sample = tokenizer(
        ["高光谱图像分类"],
        padding=True,
        truncation=True,
        return_tensors="pt",
    )

    with torch.no_grad():
        torch.onnx.export(
            model,
            (sample["input_ids"], sample["attention_mask"], sample["token_type_ids"]),
            output / "model.onnx",
            input_names=["input_ids", "attention_mask", "token_type_ids"],
            output_names=["sentence_embedding"],
            dynamic_axes={
                "input_ids": {0: "batch", 1: "sequence"},
                "attention_mask": {0: "batch", 1: "sequence"},
                "token_type_ids": {0: "batch", 1: "sequence"},
                "sentence_embedding": {0: "batch"},
            },
            opset_version=17,
            do_constant_folding=True,
            dynamo=False,
        )

    tokenizer.save_pretrained(output)
    contract = {
        "model": MODEL_NAME,
        "dimension": 512,
        "pooling": "cls",
        "normalized": True,
        "query_instruction": QUERY_INSTRUCTION,
    }
    (output / "embedding_config.json").write_text(
        json.dumps(contract, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    print(f"exported {MODEL_NAME} with CLS pooling to {output.resolve()}")


if __name__ == "__main__":
    main()
