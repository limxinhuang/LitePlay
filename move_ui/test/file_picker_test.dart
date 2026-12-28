// 文件选择器纯函数与结构体布局单元测试。
// GetOpenFileNameW 对话框本身需要实机交互，不在自动化测试中打开。

import 'dart:ffi';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:liteplay_move_ui/file_picker.dart';

void main() {
  test('parseMultiSelect：空缓冲区返回空列表', () {
    expect(parseMultiSelect([]), isEmpty);
  });

  test('parseMultiSelect：单选返回完整路径', () {
    expect(parseMultiSelect([r'C:\videos\a.mp4']), [r'C:\videos\a.mp4']);
  });

  test('parseMultiSelect：多选首段为目录，其后为文件名', () {
    expect(
      parseMultiSelect([r'C:\videos', 'a.mp4', 'b.mkv']),
      [r'C:\videos\a.mp4', r'C:\videos\b.mkv'],
    );
  });

  test('videoExtensions 覆盖设计约定的视频扩展名', () {
    for (final e in ['mp4', 'mkv', 'm4v', 'webm', 'avi', 'mov', 'ts', 'm2ts', 'wmv']) {
      expect(videoExtensions, contains(e));
    }
    // 扩展名统一小写，大小写不敏感由宿主核验。
    for (final e in videoExtensions) {
      expect(e, e.toLowerCase());
    }
  });

  test('OPENFILENAMEW 在 Windows x64 的布局为 152 字节', () {
    if (!Platform.isWindows || sizeOf<IntPtr>() != 8) {
      // 非 Windows x64 平台只验证结构体可计算布局。
      expect(sizeOf<OpenFileNameW>(), greaterThan(0));
      return;
    }
    expect(sizeOf<OpenFileNameW>(), 152);
  });
}