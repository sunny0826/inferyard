"""Human device summaries and explicit JSON; presentation never enters application requests."""

import json
import unicodedata
from dataclasses import asdict

GIB = 1024**3
REASONS = {
    "no_local_model": "未发现本地 GGUF；可用 --model 指定已有模型",
    "invalid_or_unreadable_gguf": "模型不存在、不可读或 GGUF 元数据无效",
    "invalid_or_unreadable_ninfer": "模型不存在、不可读或 NInfer 容器头部无效",
    "chat_template_unavailable": "模型缺少聊天模板",
    "host_memory_unavailable": "可用内存未检测到，无法估算模型容量",
    "insufficient_host_memory": "可用系统内存不足",
    "insufficient_output_disk": "输出位置可用磁盘不足 5 GiB",
    "output_disk_unavailable": "输出位置磁盘容量未检测到",
    "nvidia_smi_not_found": "未找到 nvidia-smi，未检测到 NVIDIA 显卡",
    "nvidia_driver_query_failed": "NVIDIA 驱动查询失败",
    "probe_timeout": "系统查询超时",
    "invalid_input": "参数无效；使用 device-check --help 查看用法",
    "io_error": "本地文件读写失败；检查路径、权限及输出目录是否已存在",
    "internal_error": "工具内部错误",
    "tool_internal_error": "工具内部错误",
    "evidence_error": "运行数据读取或存储错误",
    "cancelled": "检测已取消",
    "preflight_blocked": "设备环境检查未通过",
    "polystrata_hardware_fit": "显卡、内存与磁盘满足 PolyStrata 运行条件",
    "benchmark_hardware_fit": "按硬件实测表现匹配推荐组合",
    "fallback_llama_cpp_no_compatible_polystrata_gpu": "当前显卡/系统不满足 PolyStrata 条件，自动回退至 llama.cpp",
    "fallback_llama_cpp_insufficient_ram_for_polystrata": "系统内存不足以运行 PolyStrata 模型，自动回退至 llama.cpp",
    "fallback_llama_cpp_insufficient_disk_for_polystrata": "可用磁盘空间不足以安装 PolyStrata 模型，自动回退至 llama.cpp",
    "fallback_llama_cpp_insufficient_vram_for_polystrata": "显存不足以运行 PolyStrata 模型，自动回退至 llama.cpp",
    "disk_space_unavailable": "可用磁盘空间未检测到，无法生成默认推荐",
    "insufficient_disk_space": "可用磁盘空间不足",
}


def _reason(code):
    return REASONS.get(code, code or "缺测")


def _capacity(value):
    return "缺测" if value is None else f"{value / GIB:.2f} GiB"


def _starter_benchmark_segment(bench):
    if not isinstance(bench, dict):
        return ""
    parts = []
    passed, total, pass_rate = bench.get("passed"), bench.get("total"), bench.get("pass_rate")
    if type(passed) is int and type(total) is int and total > 0:
        pct = f"（{pass_rate * 100:.1f}%）" if isinstance(pass_rate, (int, float)) and not isinstance(pass_rate, bool) else ""
        parts.append(f"zh-core 得分 {passed}/{total}{pct}")
    speed = bench.get("speed_tps")
    if isinstance(speed, (int, float)) and not isinstance(speed, bool) and speed > 0:
        parts.append(f"{'解码速度' if bench.get('speed_metric') == 'decode_tps' else '输出吞吐'} {speed:.1f} tok/s")
    return ("；" + "，".join(parts)) if parts else ""


def _display(line):
    return "".join(c.encode("unicode_escape").decode("ascii") if unicodedata.category(c) in ("Cc", "Cf", "Cs") else c for c in line)


from inferyard.contracts.engine_profiles import compute_backend_label

_STATUS_ZH = {"inspected": "完成", "recommended": "完成", "blocked": "阻断", "error": "错误", "interrupted": "已取消"}
_ENGINE_NAMES = {
    "polystrata": "PolyStrata",
    "mlx-lm": "mlx-lm",
    "vllm": "vLLM",
    "omlx": "oMLX",
    "ninfer": "NInfer",
    "llama-cpp": "llama.cpp",
}


def _human(result):
    lines = [f"设备检测：{_STATUS_ZH.get(result.status, result.status)}"]
    report = result.details or {}
    if not (hardware := report.get("hardware")):
        lines.extend(_reason(r) for r in result.limitations)
        return "\n".join(_display(line) for line in lines)
    system = {"Darwin": "macOS"}.get(hardware.get("platform"), hardware.get("platform", "未知"))
    estimate = "（可用量为估算）" if hardware.get("memory_available_is_estimate") else ""
    lines.extend([
        f"系统：{system} / {hardware.get('architecture', '未知')}",
        f"CPU：{hardware.get('cpu_model') or '缺测'}；逻辑核 {hardware.get('logical_cpus') or '缺测'}",
        f"内存：总量 {_capacity(hardware.get('memory_total_bytes'))}，可用 {_capacity(hardware.get('memory_available_bytes'))}{estimate}",
    ])
    if hardware.get("memory_available_bytes") is None:
        lines.append("  原因：" + _reason(hardware.get("missing", {}).get("memory_available_bytes")))
    lines.append(f"磁盘：可用 {_capacity(hardware.get('disk_free_bytes'))}；{hardware.get('disk_path', '当前目录')}")
    gpu = hardware.get("gpu", {})
    for device in gpu.get("devices", []):
        if device.get("memory_kind") == "shared_host":
            memory = "统一内存" if hardware.get("platform") == "Darwin" and hardware.get("architecture") == "arm64" else "共享系统内存"
        else:
            memory = f"显存 {_capacity(device.get('memory_total_bytes'))}，可用 {_capacity(device.get('memory_free_bytes'))}"
        metal = "；支持 Metal（运行时尚未验证）" if device.get("metal_supported") is True else ""
        lines.append(f"GPU：{device.get('name', '未知')}；{memory}{metal}")
    if not gpu.get("devices"):
        lines.append("GPU：" + _reason(gpu.get("reason")))
    recommendation = report.get("recommendation", {})
    lines.append(f"本地模型：发现 {len(report.get('models', []))} 个")
    if selected := recommendation.get("selected"):
        mode = compute_backend_label(selected.get("mode")) or "CPU"
        lines.append(f"容量建议：{mode}；{selected['model_name']}；上下文长度 {selected['context_size']}；线程数 {selected['threads']}")
        lines.append(f"模型：{selected['model_path']}")
        if report.get("platform_capabilities", {}).get("live_single_run"):
            lines.append("下一步：创建测评配置并连接模型服务后开始运行（容量建议以实际加载为准）")
    else:
        lines.append("模型建议：" + _reason(recommendation.get("reason")))
    if isinstance(starter := report.get("starter_recommendation"), dict):
        if starter.get("status") == "recommended":
            raw_engine = starter.get("engine")
            engine_name = "vllm-metal" if raw_engine == "vllm" and starter.get("backend") == "metal" else _ENGINE_NAMES.get(raw_engine, raw_engine or "未知引擎")
            backend_name = compute_backend_label(starter.get("backend")) or "未知后端"
            rec_args = starter.get("recommended_args")
            args_seg = f"；推荐启动参数 {' '.join(str(a) for a in rec_args)}" if isinstance(rec_args, list) and rec_args else ""
            lines.append(
                f"默认推荐：{engine_name}（{backend_name}）· {starter.get('model_title') or '未知模型'}；"
                f"预计下载 {_capacity(starter.get('estimated_download_bytes'))}"
                f"{_starter_benchmark_segment(starter.get('benchmark'))}{args_seg}；{_reason(starter.get('reason'))}"
            )
        elif starter.get("status") == "blocked":
            lines.append("默认推荐：阻断 — " + _reason(starter.get("reason")))
    capabilities = report.get("platform_capabilities", {})
    if not capabilities.get("live_single_run", False):
        lines.append(f"平台限制：{system} 实时测评未支持；可使用离线报告流程")
    elif not capabilities.get("live_experiments", False):
        lines.append("平台限制：批量实时测试仅支持指定引擎（KVMem、NInfer、llama.cpp（PrismML 分支））；以实际配置检查为准")
    if result.evidence_dir:
        lines.append(f"保存：{result.evidence_dir}/device-preflight.json")
    lines.append("本次未发送模型请求；检测结果不表示服务已就绪。")
    return "\n".join(_display(line) for line in lines)


def format_result(result, output_format):
    if result.command == "progress" and result.status == "inspected":
        return json.dumps(result.details, ensure_ascii=False, allow_nan=False)
    if result.command == "device-check" and output_format == "human":
        return _human(result)
    return json.dumps(asdict(result), ensure_ascii=False, allow_nan=False)


def presentation_context(argv):
    """Retain explicit JSON even when the sanitized parser rejects other device arguments."""
    if not argv or argv[0] != "device-check":
        return "unknown", "json"
    output_format = "human"
    for index, token in enumerate(argv[1:], start=1):
        if token == "--":
            break
        option, separator, value = token.partition("=")
        if len(option) <= 2 or not option.startswith("--"):
            continue
        if "--json".startswith(option) and not separator:
            output_format = "json"
        elif "--format".startswith(option):
            value = value if separator else argv[index + 1] if index + 1 < len(argv) else None
            if value in ("human", "json"):
                output_format = value
    return "device-check", output_format
