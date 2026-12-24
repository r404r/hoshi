# Hoshi 本地实时离线语音 Agent 架构设计

本文档描述 Hoshi Web Chat 中**全双工、低延迟、100% 本地离线运行的实时语音对话系统**的设计与实现，重点优化中 / 日 / 英三语口语对话（尤其是日语对话练习场景）。

## 1. 两种可自由切换的离线对话架构

Hoshi 在语音设置面板中内置了两种架构模式，用户可随时切换对比体验：

### 模式 A：级联全双工模式（`cascade`，默认）
`麦克风 → 频带 VAD + Smart Turn v3 语义停顿判定 → 分段流式 Whisper → Qwen4-35B-A3B → 首子句急切切分 → 多引擎并发 TTS → Web Audio 无缝播放`

- **最大优势**：直接复用用户的大尺寸主力模型（如 `Qwen4-35B-A3B-6bit`），对话智商与日语纠错/教学能力最强，完整记录自动写入常规聊天历史。
- **Smart Turn v3（`pipecat-ai/smart-turn-v3`，~8.7 MB ONNX）**：本地 CPU 仅需 ~15–40ms，基于语音韵律与语义判断用户是否真的说完。日语练习时停顿思考（如「えーと…」）不会被强行截断，真正说完时则立即提交。
- **增量分段 STT**：长段发言过程中一边说一边推送 `0x02` 实时字幕预览，呼吸停顿时通过 `0x01` 提前后台转写前段，说完仅转写最后几秒尾巴。

### 模式 B：原生端到端全双工模式（`haru-4b`）
`麦克风 (24kHz 133ms PCM) ⇄ /api/sessions/{id}/voice/haru/ws ⇄ Haru-4B (MLX 8-bit)`

- **最大优势**：基于 `higurashi-ai/Haru-4B`（Qwen3.5-4B 底座 + Apache 2.0），以 **7.5Hz（133.3ms/帧）** 端到端同时听与说，无 ASR→LLM→TTS 串行边界，天然支持抢话打断、重叠说话与自然日语相槌（あいづち）。
- **注意事项**：首次运行会从 Hugging Face 下载约 10GB 权重；真全双工建议佩戴耳机以获得最佳打断体验。

## 2. 整体架构图

```mermaid
flowchart LR
    Mic["浏览器麦克风<br/>AEC / NS / AGC"] --> Mode{"对话架构切换"}
    Mode -->|"cascade (Qwen4-35B)"| VAD["频带 VAD + 350ms 预缓冲<br/>+ Smart Turn v3 (0x03)"]
    VAD -->|"0x01/0x02/0x00 WAV & interrupt"| WS["/api/sessions/{id}/voice/ws"]
    WS --> STT["常驻 whisper-server<br/>large-v3-turbo-q5_0 / small"]
    STT --> LLM["本地 LLM (Qwen4-35B-A3B)<br/>Thinking Off + 口语提示"]
    LLM --> Split["首子句急切切分器"]
    Split --> TTS["多引擎并发 TTS<br/>AivisSpeech / Qwen3-TTS 1.7B & 0.6B<br/>VOICEVOX / Kokoro-82M / Piper / Say"]
    TTS --> Player["Web Audio API 无缝队列"]

    Mode -->|"haru-4b (133ms 全双工)"| HWS["/api/sessions/{id}/voice/haru/ws"]
    HWS <-->|"24kHz 3200-sample Int16 PCM"| Haru["Haru-4B MLX 8-bit<br/>haru_bridge.py"]
    Haru --> Player
    Player --> Speaker["扬声器 / 耳机"]
```

## 3. 多引擎 TTS 与智能自动切换

Hoshi 内置 8 种本地离线 TTS 选项，可在语音设置面板一键安装、实时切换并试听日语 / 中文（`POST /api/voice/preview`）：

| 模式 | 引擎 | 特点 | 安装方式 |
|---|---|---|---|
| **`auto`（智能自动切换）** | AivisSpeech → VOICEVOX（日语）→ Qwen3-TTS (MLX) → Piper / Say | 日语句子优先走最自然的情感日语引擎，中/英走 MLX-Audio，未装组件平滑降级 | 无需配置 |
| **`aivisspeech`** | AivisSpeech Engine (`127.0.0.1:10101`) | 基于 Style-Bert-VITS2 的最新情感日语 TTS，抑扬顿挫与语气极自然；兼容 VOICEVOX API | 面板「AivisSpeech 一键安装」（自动下载官方 macOS arm64 无头版） |
| **`qwen3-tts-1.7b`** | `mlx-audio` + `Qwen3-TTS-12Hz-1.7B-CustomVoice-bf16` | 最高拟人度多语种模型（中/日/英全能，情绪表现更丰富） | 共用 MLX-Audio 隔离环境 |
| **`qwen3-tts`** | `mlx-audio` + `Qwen3-TTS-12Hz-0.6B-CustomVoice-bf16` | 轻量拟人多语种模型（速度与显存更均衡） | 面板「MLX-Audio 一键安装」 |
| **`kokoro`** | `mlx-audio` + `Kokoro-82M-bf16` | 极快（~0.2–0.7s/句）、显存占用极低 | 共用 MLX-Audio 隔离环境 |
| **`voicevox`** | VOICEVOX Engine (`127.0.0.1:50021`) | 经典日语口语引擎，内置春日部つむぎ / 四国めたん / 冥鳴ひまり等多角色 | 面板「VOICEVOX 一键安装」（官方 macOS arm64 无头版） |
| **`piper` / `macos-say`** | Piper / macOS 原生 `say` | 零显存保底 | 系统自带或本机安装 |

## 4. WebSocket 实时协议

### 4.1 级联模式：`GET /api/sessions/{id}/voice/ws`
客户端 → 服务端：
- Text JSON：`{"type":"config","lang":"ja"}`、`{"type":"interrupt"}`
- Binary Frame（首字节模式标记 + 16kHz PCM16 WAV）：
  - `0x00`：句尾提交，触发 LLM 流式回答与并发 TTS
  - `0x01`：长发言中途呼吸停顿分段，后台提前 Whisper 转写并缓存
  - `0x02`：说话中实时字幕预览（`transcript_partial`）
  - `0x03`：Smart Turn v3 语义/韵律停顿检测（返回 `{"type":"turn_check","complete":bool,"probability":float}`）

服务端 → 客户端：
- `state` / `turn_check` / `transcript_partial` / `transcript` / `assistant_delta` / `audio` / `turn_done` / `interrupted` / `error`

### 4.2 原生全双工模式：`GET /api/sessions/{id}/voice/haru/ws`
- 双向 Binary Frame：24kHz 单声道 Int16 PCM，每帧 3200 samples（133.3ms）。
- 服务端 Text JSON：`{"type":"state","state":"loading|ready"}`、`{"type":"text","text":"..."}`、`{"type":"error","error":"..."}`。

## 5. 管理与配置接口

- **`GET /api/voice/status`**：检测 8 项本地组件状态（`whisper_server`、`whisper_model`、`mlx_audio`、`aivisspeech`、`voicevox`、`smart_turn`、`haru`、`tts`）与实时后台下载进度。
- **`PATCH /api/voice/config`**：持久化 `voice_mode`、`smart_turn`、`whisper_model`、`tts_engine`、`voicevox_speaker` 等配置（严格限制仅回环地址）。
- **`POST /api/voice/setup?target=whisper|mlx-audio|aivisspeech|voicevox|smart-turn|haru`**：按组件一键安装，SSE 推送实时下载百分比、速度与日志。
- **`POST /api/voice/preview`**：使用当前选中的 TTS 引擎合成试听音频，响应头 `X-Hoshi-TTS-Engine` 明确标示实际生效引擎。
