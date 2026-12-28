/// Windows 本机文件选择器（GetOpenFileNameW，多选）。
/// 选择结果只是候选路径；宿主在调用者权限下重新核验（契约 2.3，A09）。
library;

import 'dart:ffi';

import 'package:ffi/ffi.dart';

final _comdlg32 = DynamicLibrary.open('comdlg32.dll');
final _getOpenFileNameW = _comdlg32.lookupFunction<
    Int32 Function(Pointer<OpenFileNameW>),
    int Function(Pointer<OpenFileNameW>)>('GetOpenFileNameW');

/// OPENFILENAMEW（x64 布局与 C 一致，sizeOf 应为 152）。
final class OpenFileNameW extends Struct {
  @Uint32()
  external int lStructSize;
  @IntPtr()
  external int hwndOwner;
  @IntPtr()
  external int hInstance;
  external Pointer<Utf16> lpstrFilter;
  external Pointer<Utf16> lpstrCustomFilter;
  @Uint32()
  external int nMaxCustFilter;
  @Uint32()
  external int nFilterIndex;
  external Pointer<Utf16> lpstrFile;
  @Uint32()
  external int nMaxFile;
  external Pointer<Utf16> lpstrFileTitle;
  @Uint32()
  external int nMaxFileTitle;
  external Pointer<Utf16> lpstrInitialDir;
  external Pointer<Utf16> lpstrTitle;
  @Uint32()
  external int flags;
  @Uint16()
  external int nFileOffset;
  @Uint16()
  external int nFileExtension;
  external Pointer<Utf16> lpstrDefExt;
  @IntPtr()
  external int lCustData;
  external Pointer<Void> lpfnHook;
  external Pointer<Utf16> lpTemplateName;
  external Pointer<Void> pvReserved;
  @Uint32()
  external int dwReserved;
  @Uint32()
  external int flagsEx;
}

const _ofnAllowMultiSelect = 0x200;
const _ofnExplorer = 0x80000;
const _ofnFileMustExist = 0x1000;
const _ofnPathMustExist = 0x800;
const _ofnNoChangeDir = 0x8;

/// 视频扩展名（与设计 5.4 / server/media.go 一致，大小写不敏感由宿主核验）。
const videoExtensions = [
  'mp4', 'mkv', 'm4v', 'webm', 'avi', 'mov', 'ts', 'm2ts', 'mpg', 'mpeg', 'wmv', 'flv',
];

/// 解析多选缓冲区：首段为目录（多选）或完整路径（单选），
/// 随后各段为文件名，双空结尾。纯函数，供单元测试。
List<String> parseMultiSelect(List<String> segments) {
  if (segments.isEmpty) return const [];
  if (segments.length == 1) return [segments[0]];
  final dir = segments[0];
  return [for (final name in segments.skip(1)) '$dir\\$name'];
}

String fileFilter({required bool binding}) => binding
    ? '搬移绑定文件\u0000*.lpmove\u0000\u0000'
    : '视频文件\u0000${videoExtensions.map((e) => '*.$e').join(';')}\u0000所有文件\u0000*.*\u0000\u0000';

List<String> pickVideoFiles() => _pickFiles(binding: false);
List<String> pickBindingFile() => _pickFiles(binding: true);

List<String> _pickFiles({required bool binding}) {
  final title = binding ? '选择绑定文件（.lpmove）' : '选择要搬移的视频';
  final ofn = calloc<OpenFileNameW>();
  final filter = fileFilter(binding: binding).toNativeUtf16();
  const bufChars = 65536;
  final buf = calloc<Uint16>(bufChars);
  final titlePtr = title.toNativeUtf16();
  try {
    ofn.ref
      ..lStructSize = sizeOf<OpenFileNameW>()
      ..lpstrFilter = filter
      ..nFilterIndex = 1
      ..lpstrFile = buf.cast<Utf16>()
      ..nMaxFile = bufChars
      ..lpstrTitle = titlePtr
      ..flags = (binding ? 0 : _ofnAllowMultiSelect) | _ofnExplorer | _ofnFileMustExist | _ofnPathMustExist | _ofnNoChangeDir;
    if (_getOpenFileNameW(ofn) == 0) return const [];
    // 读取双空结尾的 UTF-16 段。
    final segments = <String>[];
    var start = 0;
    for (var i = 0; i < bufChars; i++) {
      if (buf[i] == 0) {
        if (i == start) break; // 双空
        segments.add(String.fromCharCodes(buf.asTypedList(i).sublist(start, i)));
        start = i + 1;
      }
    }
    return parseMultiSelect(segments);
  } finally {
    calloc.free(ofn);
    calloc.free(filter);
    calloc.free(buf);
    calloc.free(titlePtr);
  }
}