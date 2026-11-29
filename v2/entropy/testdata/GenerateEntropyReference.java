import java.io.ByteArrayOutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.Map;
import io.github.flanglet.kanzi.EntropyEncoder;
import io.github.flanglet.kanzi.bitstream.DefaultOutputBitStream;
import io.github.flanglet.kanzi.entropy.EntropyCodecFactory;

// Run from this directory with Kanzi Java classes on the classpath.
public class GenerateEntropyReference {
  public static void main(String[] args) throws Exception {
    byte[] input = new byte[12291];
    int state = 12345;
    for (int i = 0; i < input.length; i++) {
      state = state * 1664525 + 1013904223;
      switch ((i / 1024) % 3) {
        case 0: input[i] = (byte) (i % 13); break;
        case 1: input[i] = (byte) (state >>> 24); break;
        default: input[i] = (byte) ((state >>> 24) & 3); break;
      }
    }
    Files.write(Path.of("reference-input.bin"), input);
    for (String name : new String[]{"TPAQ", "TPAQX"}) {
      for (int version : new int[]{6, 7, 8}) {
        Map<String, Object> ctx = new HashMap<>();
        ctx.put("entropy", name);
        ctx.put("bsVersion", version);
        ctx.put("blockSize", 32768);
        ctx.put("size", input.length);
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        DefaultOutputBitStream bits = new DefaultOutputBitStream(out, 16384);
        EntropyEncoder encoder = EntropyCodecFactory.newEncoder(bits, ctx,
            EntropyCodecFactory.getType(name));
        if (encoder.encode(input, 0, input.length) != input.length)
          throw new IllegalStateException("short encode");
        encoder.dispose();
        bits.close();
        Files.write(Path.of(name.toLowerCase() + "-v" + version + ".bin"), out.toByteArray());
      }
    }
  }
}
