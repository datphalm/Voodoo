import java.io.BufferedInputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;

/** A single owned object and static field, served over the bridge's private pipes. */
public final class Fixture {
    private static final class Player {
        volatile int score = 100;
    }

    private static final Player LIVE = new Player();
    private static volatile int level = 7;
    private static int collections;

    // The agent never keeps a strong JNI reference to LIVE. Each command must
    // resolve its tag again, including immediately after an explicit collection.
    private static native void discover(Class<?> playerType);
    private static native long[] inspect(Player live, int operation, int value);

    private static String command(String line) {
        int operation = 0;
        int value = 0;
        if (line.equals("gc")) {
            long before = inspect(LIVE, 0, 0)[5];
            System.gc();
            if (inspect(LIVE, 0, 0)[5] <= before) {
                return "{\"error\":\"System.gc did not produce a JVMTI GarbageCollectionFinish event\"}";
            }
            collections++;
        } else if (!line.equals("status")) {
            String prefix;
            if (line.startsWith("set root level ")) {
                prefix = "set root level ";
                operation = 1;
            } else if (line.startsWith("set player score ")) {
                prefix = "set player score ";
                operation = 2;
            } else {
                return "{\"error\":\"invalid JVM fixture command\"}";
            }
            String token = line.substring(prefix.length());
            try {
                value = Integer.parseInt(token);
                if (!Integer.toString(value).equals(token)) throw new NumberFormatException();
            } catch (NumberFormatException badValue) {
                return "{\"error\":\"expected signed int32\"}";
            }
        }

        long[] state = inspect(LIVE, operation, value);
        if (level != state[0] || LIVE.score != state[1] ||
            (operation == 1 && level != value) || (operation == 2 && LIVE.score != value)) {
            throw new IllegalStateException("Java and JNI field reads differ");
        }
        return "{\"pid\":" + ProcessHandle.current().pid() +
            ",\"collections\":" + collections +
            ",\"evidence\":{\"runtime\":\"JVM\",\"javaVersion\":" + Runtime.version().feature() +
            ",\"jvmtiVersion\":" + state[6] + ",\"loadedClasses\":" + state[2] +
            ",\"classes\":[\"Fixture\",\"Fixture$Player\"]" +
            ",\"fields\":[\"static Fixture.level:I\",\"Fixture$Player.score:I\"]" +
            ",\"taggedInstances\":" + state[3] + ",\"tag\":" + state[4] +
            ",\"gcEvents\":" + state[5] + ",\"identity\":" + System.identityHashCode(LIVE) +
            ",\"javaLevel\":" + level + ",\"javaScore\":" + LIVE.score + "}" +
            ",\"nodes\":[{\"id\":\"root\",\"name\":\"Fixture\",\"role\":\"class\"," +
            "\"cells\":{\"level\":" + state[0] + "},\"writable\":[\"level\"]}," +
            "{\"id\":\"player\",\"parent\":\"root\",\"name\":\"Fixture$Player\"," +
            "\"role\":\"instance\",\"cells\":{\"score\":" + state[1] +
            "},\"writable\":[\"score\"]}]}";
    }

    private static void serve() throws IOException {
        BufferedInputStream input = new BufferedInputStream(System.in);
        byte[] bytes = new byte[96];
        int size = 0;
        boolean invalid = false;
        for (;;) {
            int ch = input.read();
            if (ch == -1) {
                if (size != 0 || invalid) throw new IOException("truncated JVM fixture command");
                return;
            }
            if (ch != '\n') {
                if (size == bytes.length || ch > 127 || ch == 0) invalid = true;
                else bytes[size++] = (byte) ch;
                continue;
            }
            if (size > 0 && bytes[size - 1] == '\r') size--;
            String line = invalid ? "" : new String(bytes, 0, size, StandardCharsets.US_ASCII);
            System.out.println(command(line));
            if (System.out.checkError()) return; // flush and detect closed parent pipe
            size = 0;
            invalid = false;
        }
    }

    public static void main(String[] args) throws IOException {
        if (args.length != 0) throw new IllegalArgumentException("unexpected arguments");
        discover(Player.class);
        try {
            serve();
        } finally {
            // The VDP bridge normally restores these in reverse receipt order.
            if (LIVE.score != 100) inspect(LIVE, 2, 100);
            if (level != 7) inspect(LIVE, 1, 7);
        }
    }
}
