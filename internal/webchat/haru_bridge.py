import argparse
import asyncio
import queue
import threading
import traceback

import numpy as np
import uvicorn
from fastapi import FastAPI, WebSocket, WebSocketDisconnect

FRAME_SAMPLES = 3200  # 133.3 ms @ 24 kHz

app = FastAPI()

_model = None
_model_lock = threading.Lock()
_quantize = 8
_repo = "higurashi-ai/Haru-4B"


def get_model():
    global _model
    with _model_lock:
        if _model is None:
            from haru_mlx import HaruModel
            kwargs = {}
            if _quantize == 8:
                kwargs["quantize"] = 8
            _model = HaruModel.from_pretrained(_repo, **kwargs)
        return _model


@app.get("/health")
def health():
    return {"ok": True, "loaded": _model is not None, "repo": _repo, "quantize": _quantize}


@app.websocket("/duplex")
async def duplex(ws: WebSocket):
    await ws.accept()
    lang = ws.query_params.get("lang", "ja")
    ref_path = ws.query_params.get("ref", "")
    system_prompt = ws.query_params.get("prompt", "")
    if not system_prompt:
        if lang.startswith("ja"):
            system_prompt = "あなたは親しみやすい日本語の会話パートナーです。自然な相槌や抑揚を交えて、楽しく日本語で会話しましょう。"
        elif lang.startswith("zh"):
            system_prompt = "你是一个亲切自然的中文语音对话伙伴，像朋友打电话一样轻松交流。"
        else:
            system_prompt = "You are a warm, natural conversational partner. Speak casually and naturally."

    in_q: "queue.Queue[bytes | None]" = queue.Queue(maxsize=48)
    loop = asyncio.get_running_loop()
    stop_evt = threading.Event()

    def worker():
        try:
            asyncio.run_coroutine_threadsafe(
                ws.send_json({"type": "state", "state": "loading", "detail": "Loading Haru-4B (MLX 8-bit)…"}),
                loop,
            )
            from haru_mlx import DuplexConfig, DuplexSession
            from haru_mlx.audio import load_audio, prepare_reference

            model = get_model()
            voice_ref = None
            if ref_path:
                try:
                    voice_ref = prepare_reference(load_audio(ref_path))
                except Exception:
                    voice_ref = None
            if voice_ref is None:
                # Minimal neutral fallback if no reference clip exists.
                voice_ref = prepare_reference(np.zeros(24000 * 3, dtype=np.float32))

            session = DuplexSession(
                model,
                system_prompt=system_prompt,
                reference=voice_ref,
                config=DuplexConfig(seed=0),
            )
            frame = session.start()
            asyncio.run_coroutine_threadsafe(
                ws.send_json({"type": "state", "state": "ready", "sample_rate": 24000, "frame_samples": FRAME_SAMPLES}),
                loop,
            )
            if getattr(frame, "audio", None) is not None and len(frame.audio) > 0:
                pcm = np.clip(np.asarray(frame.audio, dtype=np.float32), -1.0, 1.0)
                pcm16 = (pcm * 32767.0).astype(np.int16).tobytes()
                asyncio.run_coroutine_threadsafe(ws.send_bytes(pcm16), loop)
            if getattr(frame, "text", None):
                asyncio.run_coroutine_threadsafe(
                    ws.send_json({"type": "text", "text": str(frame.text)}),
                    loop,
                )

            while not stop_evt.is_set() and not getattr(frame, "done", False):
                try:
                    raw = in_q.get(timeout=0.2)
                except queue.Empty:
                    continue
                if raw is None:
                    break
                user_i16 = np.frombuffer(raw, dtype=np.int16)
                user_f32 = user_i16.astype(np.float32) / 32768.0
                if len(user_f32) < FRAME_SAMPLES:
                    user_f32 = np.pad(user_f32, (0, FRAME_SAMPLES - len(user_f32)))
                elif len(user_f32) > FRAME_SAMPLES:
                    user_f32 = user_f32[:FRAME_SAMPLES]
                frame = session.step(user_f32)
                if getattr(frame, "audio", None) is not None and len(frame.audio) > 0:
                    pcm = np.clip(np.asarray(frame.audio, dtype=np.float32), -1.0, 1.0)
                    pcm16 = (pcm * 32767.0).astype(np.int16).tobytes()
                    asyncio.run_coroutine_threadsafe(ws.send_bytes(pcm16), loop)
                if getattr(frame, "text", None):
                    asyncio.run_coroutine_threadsafe(
                        ws.send_json({"type": "text", "text": str(frame.text)}),
                        loop,
                    )
        except Exception as e:
            traceback.print_exc()
            asyncio.run_coroutine_threadsafe(
                ws.send_json({"type": "error", "error": str(e)}),
                loop,
            )

    t = threading.Thread(target=worker, daemon=True)
    t.start()
    try:
        while True:
            msg = await ws.receive()
            if msg["type"] == "websocket.disconnect":
                break
            if msg.get("bytes") is not None:
                try:
                    in_q.put_nowait(msg["bytes"])
                except queue.Full:
                    try:
                        in_q.get_nowait()
                    except queue.Empty:
                        pass
                    in_q.put_nowait(msg["bytes"])
            elif msg.get("text"):
                pass
    except WebSocketDisconnect:
        pass
    finally:
        stop_evt.set()
        try:
            in_q.put_nowait(None)
        except queue.Full:
            pass
        t.join(timeout=3.0)


def main():
    global _quantize, _repo
    parser = argparse.ArgumentParser()
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--repo", default="higurashi-ai/Haru-4B")
    parser.add_argument("--quantize", type=int, default=8)
    args = parser.parse_args()
    _repo = args.repo
    _quantize = args.quantize
    uvicorn.run(app, host=args.host, port=args.port, log_level="warning")


if __name__ == "__main__":
    main()
