# SPDX-License-Identifier: Apache-2.0
"""Packs a firmware image the way that "devlink dev flash" wants it: one device, one component, compressed."""
import lzma, struct


def tlv(kind, body):
    b = struct.pack(">BBH", 0, kind, len(body)) + body
    return b + bytes(-len(b) % 4)


def group(*parts):
    b = b"".join(parts)
    return tlv(1, struct.pack(">HH", len(parts), len(b))) + b


def pack(image, psid):
    raw = b"#BIN.COMPONENT!#" + image
    filters = [{"id": lzma.FILTER_LZMA2, "dict_size": 1 << 16}]
    block = lzma.compress(raw, format=lzma.FORMAT_XZ, check=lzma.CHECK_CRC32, filters=filters)
    device = group(tlv(0x2A, psid.encode()), tlv(0x22, struct.pack(">HHI", 0, 0, 0)))
    component = group(tlv(4, struct.pack(">HHIII", 0, 0, 0, 0, len(image))))
    package = lambda at: group(tlv(2, struct.pack(">HHIIII3xBI", 1, 1, at, len(block), 0, len(raw), 1, 0)))
    at = 16 + len(package(0)) + len(device) + len(component)
    return b"MLNX.MFA2.XZ.00!" + package(at) + device + component + block + bytes(16)
