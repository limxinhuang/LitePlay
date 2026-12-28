import 'package:material_ui/material_ui.dart';

const background = Color(0xfff3f7ff),
    panel = Colors.white,
    accentBlue = Color(0xff304cdb),
    textInk = Color(0xff14274c),
    muted = Color(0xff536686),
    focusBlue = Color(0xffc1deff),
    overlay = Color(0xf5ffffff);

const sky = LinearGradient(
  colors: [Color(0xffd8f8f6), Color(0xffe4eaff), Color(0xfff4efff)],
  begin: Alignment.topLeft,
  end: Alignment.bottomRight,
);

class PlayMark extends StatelessWidget {
  const PlayMark({super.key, this.size = 36});
  final double size;

  @override
  Widget build(BuildContext context) => Container(
    width: size,
    height: size,
    decoration: BoxDecoration(
      gradient: const LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: [Color(0xff00c9cc), Color(0xff3159ff), Color(0xff7c45fa)],
      ),
      borderRadius: BorderRadius.circular(size * .31),
      boxShadow: const [
        BoxShadow(
          color: Color(0x303953fa),
          blurRadius: 14,
          offset: Offset(0, 5),
        ),
      ],
    ),
    child: Icon(
      Icons.play_arrow_rounded,
      size: size * .86,
      color: Colors.white,
    ),
  );
}

// Draw the same orbit on compact cards and the pairing screen.
class Orbit extends CustomPainter {
  const Orbit();
  @override
  void paint(Canvas canvas, Size size) {
    final stroke = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.2;
    canvas.save();
    canvas.translate(size.width * .86, size.height * .15);
    canvas.rotate(-.55);
    for (var i = 0; i < 9; i++) {
      stroke.color = Color.lerp(
        const Color(0x705640ff),
        const Color(0x1800b4b8),
        i / 8,
      )!;
      canvas.drawOval(
        Rect.fromCenter(
          center: Offset.zero,
          width: 112.0 + i * 31,
          height: 40.0 + i * 16,
        ),
        stroke,
      );
    }
    canvas.drawCircle(
      const Offset(0, 36),
      5,
      Paint()..color = const Color(0xff00bfba),
    );
    canvas.drawCircle(const Offset(-87, 0), 3, Paint()..color = Colors.white);
    canvas.restore();
  }

  @override
  bool shouldRepaint(Orbit oldDelegate) => false;
}
