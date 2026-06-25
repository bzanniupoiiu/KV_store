import socket

from embeddings import vector_to_csv


def encode_resp(*parts):
    out = [f"*{len(parts)}\r\n".encode("utf-8")]
    for part in parts:
        if not isinstance(part, bytes):
            part = str(part).encode("utf-8")
        out.append(f"${len(part)}\r\n".encode("utf-8"))
        out.append(part)
        out.append(b"\r\n")
    return b"".join(out)


class KvstoreClient:
    def __init__(self, host="127.0.0.1", port=8888, timeout=5):
        self.host = host
        self.port = int(port)
        self.timeout = timeout

    def command(self, *parts):
        with socket.create_connection((self.host, self.port), timeout=self.timeout) as sock:
            sock.sendall(encode_resp(*parts))
            return self._read_value(sock)

    def _read_line(self, sock):
        data = bytearray()
        while True:
            ch = sock.recv(1)
            if not ch:
                raise EOFError("kvstore connection closed")
            data += ch
            if data.endswith(b"\r\n"):
                return bytes(data[:-2])

    def _read_value(self, sock):
        line = self._read_line(sock)
        prefix = line[:1]
        body = line[1:]

        if prefix == b"+":
            return body.decode("utf-8")
        if prefix == b"-":
            raise RuntimeError(body.decode("utf-8"))
        if prefix == b":":
            return int(body)
        if prefix == b"$":
            size = int(body)
            if size < 0:
                return None
            payload = b""
            while len(payload) < size + 2:
                payload += sock.recv(size + 2 - len(payload))
            return payload[:size].decode("utf-8")
        if prefix == b"*":
            return [self._read_value(sock) for _ in range(int(body))]

        raise RuntimeError(f"unknown RESP prefix: {prefix!r}")


class KvstoreVectorStore:
    def __init__(self, client, dim):
        self.client = client
        self.dim = int(dim)

    def upsert(self, key, answer, vector):
        if len(vector) != self.dim:
            raise ValueError(f"vector dim mismatch: got={len(vector)} expected={self.dim}")

        ret = self.client.command("VSET", key, answer, self.dim, vector_to_csv(vector))
        if ret != "OK":
            raise RuntimeError(f"VSET failed: {ret}")

    def search(self, vector, top_k=5, threshold=0.2):
        if len(vector) != self.dim:
            raise ValueError(f"vector dim mismatch: got={len(vector)} expected={self.dim}")

        rows = self.client.command(
            "VSEARCH",
            self.dim,
            vector_to_csv(vector),
            int(top_k),
            float(threshold),
        )

        return [
            {"key": row[0], "answer": row[1], "score": float(row[2])}
            for row in rows
        ]
