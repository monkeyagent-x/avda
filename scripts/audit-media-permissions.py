#!/usr/bin/env python3
"""Read-only audit of media access for Jellyfin and AVDA on the Docker host."""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from pathlib import Path
from typing import Any


INTERNAL_PREFIX = ".avda-"


def command(args: list[str]) -> str:
    result = subprocess.run(args, check=True, text=True, capture_output=True)
    return result.stdout.strip()


def read_jellyfin_identity(container: str) -> tuple[int, int, list[int]]:
    uid = int(command(["docker", "exec", container, "id", "-u"]))
    gid = int(command(["docker", "exec", container, "id", "-g"]))
    groups = sorted({int(value) for value in command(["docker", "exec", container, "id", "-G"]).split()})
    if gid not in groups:
        groups.append(gid)
        groups.sort()
    return uid, gid, groups


def read_avda_identity(service: str) -> tuple[int, int, list[int]]:
    pid = command(["systemctl", "show", service, "-p", "MainPID", "--value"])
    if not pid or pid == "0":
        raise RuntimeError(f"systemd 服务 {service} 没有运行中的主进程")
    status = Path(f"/proc/{pid}/status").read_text()
    values: dict[str, list[int]] = {}
    for line in status.splitlines():
        key, separator, raw = line.partition(":")
        if separator and key in {"Uid", "Gid", "Groups"}:
            values[key] = [int(value) for value in raw.split()]
    uid = values["Uid"][0]
    gid = values["Gid"][0]
    groups = sorted(set(values.get("Groups", []) + [gid]))
    return uid, gid, groups


def jellyfin_mount(container: str, host_path: Path) -> tuple[str, bool]:
    mounts = json.loads(command(["docker", "inspect", "--format", "{{json .Mounts}}", container]))
    matches: list[tuple[int, str, bool]] = []
    for mount in mounts:
        if mount.get("Type") != "bind":
            continue
        source = Path(mount["Source"]).resolve()
        try:
            relative = host_path.relative_to(source)
        except ValueError:
            continue
        destination = Path(mount["Destination"])
        container_path = str(destination / relative)
        matches.append((len(str(source)), container_path, bool(mount.get("RW"))))
    if not matches:
        raise RuntimeError(f"Jellyfin 没有 bind mount 覆盖目标路径 {host_path}")
    _, container_path, writable = max(matches)
    return container_path, writable


def skip_internal(name: str) -> bool:
    return name.startswith(INTERNAL_PREFIX)


def scan_as_identity(root: Path, role: str, uid: int, gid: int, groups: list[int], max_examples: int) -> dict[str, Any]:
    group_arg = ",".join(str(value) for value in groups)
    result = subprocess.run(
        [
            "setpriv",
            f"--reuid={uid}",
            f"--regid={gid}",
            f"--groups={group_arg}",
            sys.executable,
            str(Path(__file__).resolve()),
            "_scan",
            role,
            str(root),
            str(max_examples),
        ],
        check=True,
        text=True,
        capture_output=True,
    )
    return json.loads(result.stdout)


def scan_current_identity(role: str, root: Path, max_examples: int) -> None:
    if role == "jellyfin":
        directory_mode = os.R_OK | os.X_OK
        file_mode = os.R_OK
        directory_problem = "目录缺少读取或遍历权限"
        file_problem = "文件不可读"
    else:
        directory_mode = os.W_OK | os.X_OK
        file_mode = 0
        directory_problem = "AVDA 无法在目录中新建、替换或移除文件"

    issues: list[dict[str, str]] = []
    issue_count = 0
    walk_errors = 0

    def record(path: str, problem: str) -> None:
        nonlocal issue_count
        issue_count += 1
        if len(issues) < max_examples:
            issues.append({"path": path, "problem": problem})

    if not os.access(root, directory_mode):
        record(str(root), directory_problem)

    def onerror(error: OSError) -> None:
        nonlocal walk_errors
        walk_errors += 1
        record(error.filename or str(root), f"無法列舉目錄: {error.strerror or error}")

    for current, directories, files in os.walk(root, topdown=True, followlinks=False, onerror=onerror):
        directories[:] = [name for name in directories if not skip_internal(name)]
        for name in directories:
            path = os.path.join(current, name)
            if os.path.islink(path):
                record(path, "符號連結目錄；AVDA 的安全整理不會跟隨此路徑")
                directories.remove(name)
                continue
            if not os.access(path, directory_mode):
                record(path, directory_problem)
        if role == "jellyfin":
            for name in files:
                if skip_internal(name):
                    continue
                path = os.path.join(current, name)
                if os.path.islink(path):
                    if not os.access(path, file_mode):
                        record(path, file_problem)
                elif not os.access(path, file_mode):
                    record(path, file_problem)

    print(json.dumps({"role": role, "issue_count": issue_count, "walk_errors": walk_errors, "examples": issues}, ensure_ascii=False))


def ownership_summary(root: Path, jellyfin_uid: int, jellyfin_gid: int, max_examples: int) -> dict[str, Any]:
    mismatches = 0
    directory_mismatches = 0
    file_mismatches = 0
    examples: list[dict[str, Any]] = []

    def inspect(path: str, is_directory: bool) -> None:
        nonlocal mismatches, directory_mismatches, file_mismatches
        try:
            info = os.lstat(path)
        except OSError:
            return
        if (info.st_uid, info.st_gid) == (jellyfin_uid, jellyfin_gid):
            return
        mismatches += 1
        if is_directory:
            directory_mismatches += 1
        else:
            file_mismatches += 1
        if len(examples) < max_examples:
            examples.append({
                "path": path,
                "owner": f"{info.st_uid}:{info.st_gid}",
                "mode": format(info.st_mode & 0o7777, "04o"),
                "kind": "directory" if is_directory else "file",
            })

    inspect(str(root), True)
    for current, directories, files in os.walk(root, topdown=True, followlinks=False):
        directories[:] = [name for name in directories if not skip_internal(name)]
        for name in directories:
            inspect(os.path.join(current, name), True)
        for name in files:
            if not skip_internal(name):
                inspect(os.path.join(current, name), False)
    return {
        "mismatches": mismatches,
        "directory_mismatches": directory_mismatches,
        "file_mismatches": file_mismatches,
        "examples": examples,
    }


def print_scan(label: str, result: dict[str, Any]) -> None:
    print(f"\n{label}: {result['issue_count']} 项需要关注（不可遍历目录 {result['walk_errors']} 个）")
    for item in result["examples"]:
        print(f"  - {json.dumps(item['path'], ensure_ascii=False)}：{item['problem']}")
    if result["issue_count"] > len(result["examples"]):
        print(f"  … 另有 {result['issue_count'] - len(result['examples'])} 项未展开")


def print_ownership(label: str, result: dict[str, Any]) -> None:
    print(
        f"\n{label}：{result['mismatches']} 项所有者不是 Jellyfin UID:GID "
        f"（目录 {result['directory_mismatches']}，文件 {result['file_mismatches']}）。"
    )
    print("  这是归属差异统计；是否影响使用以 Jellyfin 实际可读扫描为准。")
    for item in result["examples"]:
        print(f"  - {json.dumps(item['path'], ensure_ascii=False)}：{item['kind']} {item['owner']} mode={item['mode']}")
    if result["mismatches"] > len(result["examples"]):
        print(f"  … 另有 {result['mismatches'] - len(result['examples'])} 项未展开")


def audit(args: argparse.Namespace) -> int:
    if os.geteuid() != 0:
        raise RuntimeError("请在 Docker 宿主机以 root 运行，以便读取容器与服务的实际身份")
    for required in ("docker", "setpriv", "systemctl"):
        if not any(os.access(os.path.join(directory, required), os.X_OK) for directory in os.environ.get("PATH", "").split(os.pathsep)):
            raise RuntimeError(f"缺少命令：{required}")

    target_root = Path(args.target_root).resolve(strict=True)
    import_root = None if args.skip_import_root else Path(args.import_root).resolve(strict=True)
    if not target_root.is_dir() or (import_root is not None and not import_root.is_dir()):
        raise RuntimeError("目标目录或导入目录不是普通目录")

    jellyfin_uid, jellyfin_gid, jellyfin_groups = read_jellyfin_identity(args.container)
    avda_uid, avda_gid, avda_groups = read_avda_identity(args.avda_service)
    container_path, mount_rw = jellyfin_mount(args.container, target_root)
    visible = subprocess.run(["docker", "exec", args.container, "test", "-d", container_path]).returncode == 0
    container_readable = visible and subprocess.run(["docker", "exec", args.container, "test", "-r", container_path]).returncode == 0

    print(f"Jellyfin 容器：{args.container}，身份 {jellyfin_uid}:{jellyfin_gid}，附加组 {','.join(map(str, jellyfin_groups))}")
    print(f"AVDA 服务：{args.avda_service}，身份 {avda_uid}:{avda_gid}，附加组 {','.join(map(str, avda_groups))}")
    print(f"目标目录：{target_root} → 容器内 {container_path}（挂载 {'rw' if mount_rw else 'ro'}，容器可见={visible}，根目录可读={container_readable}）")
    if not visible:
        print("错误：目标目录没有挂载到 Jellyfin 容器，停止权限扫描。")
        return 2

    print_scan("Jellyfin 可读性", scan_as_identity(target_root, "jellyfin", jellyfin_uid, jellyfin_gid, jellyfin_groups, args.max_examples))
    print_scan("AVDA 目标目录写入能力", scan_as_identity(target_root, "avda", avda_uid, avda_gid, avda_groups, args.max_examples))
    print_ownership("目标目录所有权差异", ownership_summary(target_root, jellyfin_uid, jellyfin_gid, args.max_examples))

    if import_root is not None:
        print(f"\n导入目录：{import_root}")
        print_scan("AVDA 导入目录移动/清理能力", scan_as_identity(import_root, "avda", avda_uid, avda_gid, avda_groups, args.max_examples))

    return 0


def main() -> int:
    if len(sys.argv) == 5 and sys.argv[1] == "_scan":
        scan_current_identity(sys.argv[2], Path(sys.argv[3]), int(sys.argv[4]))
        return 0

    parser = argparse.ArgumentParser(description="只读检查媒体目录对 Jellyfin 和 AVDA 的访问权限，不修改任何权限。")
    parser.add_argument("--container", default="jellyfin", help="Jellyfin 容器名，默认 jellyfin")
    parser.add_argument("--avda-service", default="avda-native", help="AVDA systemd 服务名，默认 avda-native")
    parser.add_argument("--target-root", default="/mnt/disk/porn", help="宿主机媒体库根目录")
    parser.add_argument("--import-root", default="/mnt/disk/download/porn", help="宿主机导入目录")
    parser.add_argument("--skip-import-root", action="store_true", help="只扫描媒体库，不扫描导入目录")
    parser.add_argument("--max-examples", type=int, default=25, help="每类最多展示多少条路径，默认 25")
    args = parser.parse_args()
    try:
        return audit(args)
    except (OSError, RuntimeError, subprocess.CalledProcessError, KeyError, ValueError) as error:
        print(f"错误：{error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
