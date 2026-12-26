import argparse
import io
import json
import time
import wave
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import numpy as np
import onnxruntime as ort
from transformers import WhisperFeatureExtractor


def decode_wav_16k(raw: bytes) -> np.ndarray:
    with wave.open(io.BytesIO(raw), "rb") as wf:
        sr = wf.getframerate()
        ch = wf.getnchannels()
        sw = wf.getsampwidth()
        frames = wf.readframes(wf.getnframes())
    if sw == 2:
        arr = np.frombuffer(frames, dtype=np.int16).astype(np.float32) / 32768.0
    elif sw == 4:
        arr = np.frombuffer(frames, dtype=np.int32).astype(np.float32) / 2147483648.0
    else:
        arr = np.frombuffer(frames, dtype=np.uint8).astype(np.float32) / 128.0 - 1.0
    if ch > 1:
        arr = arr.reshape(-1, ch).mean(axis=1)
    if sr != 16000 and len(arr) > 0:
        new_len = max(1, int(len(arr) * 16000 / sr))
        x_old = np.linspace(0.0, 1.0, len(arr), endpoint=False)
        x_new = np.linspace(0.0, 1.0, new_len, endpoint=False)
        arr = np.interp(x_new, x_old, arr).astype(np.float32)
    return arr.astype(np.float32)


def truncate_or_pad_last_8s(arr: np.ndarray) -> np.ndarray:
    max_samples = 8 * 16000
    if len(arr) > max_samples:
        return arr[-max_samples:]
    if len(arr) < max_samples:
        pad = np.zeros(max_samples - len(arr), dtype=np.float32)
        return np.concatenate([pad, arr])
    return arr


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--model", required=True)
    args = parser.parse_args()

    so = ort.SessionOptions()
    so.execution_mode = ort.ExecutionMode.ORT_SEQUENTIAL
    so.inter_op_num_threads = 1
    so.intra_op_num_threads = 2
    so.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
    session = ort.InferenceSession(args.model, sess_options=so, providers=["CPUExecutionProvider"])
    extractor = WhisperFeatureExtractor(chunk_length=8)

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_GET(self):
            if self.path == "/health":
                body = b'{"ok":true}'
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_response(404)
            self.end_headers()

        def do_POST(self):
            if self.path != "/predict":
                self.send_response(404)
                self.end_headers()
                return
            t0 = time.monotonic()
            length = int(self.headers.get("Content-Length", "0"))
            raw = self.rfile.read(length) if length > 0 else b""
            try:
                audio = decode_wav_16k(raw)
                audio = truncate_or_pad_last_8s(audio)
                inputs = extractor(
                    audio,
                    sampling_rate=16000,
                    return_tensors="np",
                    padding="max_length",
                    max_length=8 * 16000,
                    truncation=True,
                    do_normalize=True,
                )
                feats = np.expand_dims(inputs.input_features.squeeze(0).astype(np.float32), axis=0)
                outputs = session.run(None, {"input_features": feats})
                prob = float(np.asarray(outputs[0]).reshape(-1)[0])
                pred = 1 if prob >= 0.5 else 0
                body = json.dumps({
                    "prediction": pred,
                    "probability": round(prob, 4),
                    "ms": round((time.monotonic() - t0) * 1000, 1),
                }).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            except Exception as e:
                body = json.dumps({"error": str(e)}).encode("utf-8")
                self.send_response(500)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

    server = ThreadingHTTPServer((args.host, args.port), Handler)
    server.serve_forever()


if __name__ == "__main__":
    main()
