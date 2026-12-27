import contextlib
import io
import json
import os
import struct
import sys

import numpy as np
import onnxruntime as ort
from PIL import Image

PROVIDERS = {
    "tensorrt": ("TensorrtExecutionProvider", {"trt_fp16_enable": True, "trt_max_workspace_size": 536870912}),
    "cuda": ("CUDAExecutionProvider", {"arena_extend_strategy": "kSameAsRequested", "cudnn_conv_algo_search": "HEURISTIC"}),
    "openvino": ("OpenVINOExecutionProvider", {"device_type": "GPU"}),
    "cpu": ("CPUExecutionProvider", {}),
}


def load_model(path, backend):
    available = ort.get_available_providers()
    options = ort.SessionOptions()
    options.intra_op_num_threads = 2
    options.inter_op_num_threads = 1
    with open(path, "rb") as file:
        model = file.read()
    choices = ("cuda", "openvino", "cpu")
    if os.getenv("CCTV_AI_RUNTIME") == "nvidia-tensorrt":
        choices = ("tensorrt", *choices)
    candidates = choices if backend == "auto" else (backend,)
    with contextlib.redirect_stdout(sys.stderr):
        if any(PROVIDERS[name][0] in available for name in ("cuda", "tensorrt")):
            try:
                ort.preload_dlls(directory="")
            except (AttributeError, OSError):
                pass
        for name in candidates:
            provider, config = PROVIDERS[name]
            if provider not in available:
                continue
            selected = [(provider, config)]
            if name == "tensorrt" and "CUDAExecutionProvider" in available:
                selected.append(PROVIDERS["cuda"])
            if name != "cpu":
                selected.append("CPUExecutionProvider")
            try:
                model_session = ort.InferenceSession(model, sess_options=options, providers=selected)
                if model_session.get_providers()[0] != provider:
                    continue
                input_model, = model_session.get_inputs()
                if input_model.type != "tensor(float)" or len(input_model.shape) != 4:
                    raise ValueError("Expected a float32 NCHW input")
                shape = [value if isinstance(value, int) and value > 0 else fallback
                         for value, fallback in zip(input_model.shape, [1, 3, 640, 640])]
                if shape[:2] != [1, 3] or max(shape[2:]) > 2048:
                    raise ValueError("Unsupported model dimensions")
                prediction, = model_session.run(None, {input_model.name: np.zeros(shape, dtype=np.float32)})
                rows(prediction)
                return model_session, input_model.name, shape[2:], name
            except Exception:
                if name == "cpu":
                    raise
    raise RuntimeError("Requested inference backend is unavailable")


def rows(prediction):
    if prediction.ndim != 3 or prediction.shape[0] != 1:
        raise ValueError("Expected a raw YOLO COCO detection output")
    if prediction.shape[1] == 84:
        return prediction[0].T
    if prediction.shape[2] == 84:
        return prediction[0]
    raise ValueError("Expected 4 box values and 80 COCO classes")


def detect(session, input_name, shape, jpg):
    h, w = shape
    with Image.open(io.BytesIO(jpg)) as source:
        image = source.convert("RGB")
        fraction = min(w / image.width, h / image.height)
        rw, rh = max(1, round(image.width * fraction)), max(1, round(image.height * fraction))
        x_pad, y_pad = (w - rw) // 2, (h - rh) // 2
        canvas = Image.new("RGB", (w, h), (114, 114, 114))
        canvas.paste(image.resize((rw, rh), Image.Resampling.BILINEAR), (x_pad, y_pad))
    array = np.asarray(canvas, dtype=np.float32).transpose(2, 0, 1)[None] / 255.0
    prediction, = session.run(None, {input_name: np.ascontiguousarray(array)})
    data = rows(prediction)
    ids = data[:, 4:].argmax(axis=1)
    scores = data[np.arange(len(data)), ids + 4]
    shortlisted = np.where(np.isfinite(scores) & (scores >= 0.45) & (scores <= 1))[0]
    shortlisted = shortlisted[np.argsort(scores[shortlisted])[-100:][::-1]]
    result = []
    for index in shortlisted:
        x, y, bw, bh = data[index, :4]
        box = np.clip([(x - bw / 2 - x_pad) / rw, (y - bh / 2 - y_pad) / rh,
                       (x + bw / 2 - x_pad) / rw, (y + bh / 2 - y_pad) / rh], 0, 1)
        if not np.isfinite(box).all() or box[0] >= box[2] or box[1] >= box[3]:
            continue
        category = int(ids[index])
        if any(seen["class_id"] == category and overlap(seen["box"], box) > 0.5 for seen in result):
            continue
        result.append({"class_id": category, "score": float(scores[index]), "box": box.tolist()})
    return result


def overlap(a, b):
    area_a = (a[2] - a[0]) * (a[3] - a[1])
    area_b = (b[2] - b[0]) * (b[3] - b[1])
    common = max(0, min(a[2], b[2]) - max(a[0], b[0])) * max(0, min(a[3], b[3]) - max(a[1], b[1]))
    return common / (area_a + area_b - common)


def send(message):
    print(json.dumps(message, allow_nan=False), flush=True)


if __name__ == "__main__":
    try:
        session, input_name, shape, backend = load_model(sys.argv[1], sys.argv[2])
        send({"backend": backend})
    except Exception:
        send({"error": "Model ONNX atau backend tidak kompatibel"})
        sys.exit(1)
    stream = sys.stdin.buffer
    while header := stream.read(4):
        if len(header) != 4:
            break
        length, = struct.unpack(">I", header)
        if not 0 < length <= 4 * 1024 * 1024:
            break
        frame = stream.read(length)
        if len(frame) != length:
            break
        try:
            send({"detections": detect(session, input_name, shape, frame)})
        except Exception:
            send({"error": "Inferensi tidak berhasil"})
