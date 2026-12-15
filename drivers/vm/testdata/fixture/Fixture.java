import java.io.BufferedInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.lang.invoke.MethodHandles;
import java.lang.reflect.Field;
import java.lang.reflect.Modifier;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;

/** A single owned object and static field, served over the bridge's private pipes. */
public final class Fixture {
    private static final class Player {
        volatile int score = 100;
    }

    private static Object live;
    private static Field levelField, scoreField, playerField;
    private static volatile int level = 7;
    private static int collections;

    // The agent never keeps a strong JNI reference to live. Each command must
    // resolve its tag again, including immediately after an explicit collection.
    private static native void discover(Class<?> playerType, boolean launched);
    // Bit 0 writes level and bit 1 writes score during one JNI invocation.
    private static native long[] inspect(Object player, int mask, int newLevel, int newScore);

    private static void loadCounter(String file) throws ReflectiveOperationException, IOException {
        // The only class path is the trusted bridge directory. Defining the
        // approved bytes directly never adds adjacent files to class lookup.
        Class<?> type = MethodHandles.lookup().defineClass(Files.readAllBytes(Path.of(URI.create(file))));
        if (!type.getName().equals("Counter")) throw new IllegalArgumentException("Expected Counter");
        playerField = type.getDeclaredField("player");
        scoreField = type.getDeclaredField("score");
        levelField = type.getDeclaredField("level");
        int pub = Modifier.PUBLIC;
        if (levelField.getType() != int.class || levelField.getModifiers() != (pub | Modifier.STATIC) ||
            scoreField.getType() != int.class || scoreField.getModifiers() != pub ||
            playerField.getType() != type || playerField.getModifiers() != (pub | Modifier.STATIC | Modifier.FINAL))
            throw new IllegalArgumentException("Expected Counter field layout");
        InputStream input = System.in;
        PrintStream output = System.out;
        try {
            System.setIn(InputStream.nullInputStream());
            System.setOut(System.err);
            type.getMethod("main", String[].class).invoke(null, (Object)new String[0]);
        } finally {
            System.setIn(input);
            System.setOut(output);
        }
        live = playerField.get(null);
        if (live == null || live.getClass() != type)
            throw new IllegalStateException("Expected a live Counter instance");
    }

    private static int readLevel() throws IllegalAccessException {
        return levelField == null ? level : levelField.getInt(null);
    }

    private static int readScore() throws IllegalAccessException {
        if (playerField == null) return ((Player)live).score;
        if (playerField.get(null) != live) throw new IllegalStateException("Counter identity changed");
        return scoreField.getInt(live);
    }

    private static String command(String line) throws IllegalAccessException {
        if (line.equals("gc")) {
            long before = inspect(live, 0, 0, 0)[5];
            System.gc();
            if (inspect(live, 0, 0, 0)[5] <= before) {
                return "{\"error\":\"System.gc did not produce a JVMTI GarbageCollectionFinish event\"}";
            }
            collections++;
        }
        if (line.equals("gc") || line.equals("status")) return snapshot(inspect(live, 0, 0, 0));

        final String invalid = "{\"error\":\"invalid JVM fixture command\"}";
        String[] words = line.split(" ", -1);
        if (!(words[0].equals("batch") && (words.length == 4 || words.length == 7)) &&
            !(words[0].equals("set") && words.length == 4)) return invalid;
        int mask = 0;
        int priorLevel = readLevel(), priorScore = readScore();
        int newLevel = priorLevel, newScore = priorScore;
        for (int i = 1; i < words.length; i += 3) {
            int value;
            try {
                value = Integer.parseInt(words[i+2]);
                if (!Integer.toString(value).equals(words[i+2])) return invalid;
            } catch (NumberFormatException badValue) {
                return invalid;
            }
            if (words[i].equals("root") && words[i+1].equals("level") && (mask & 1) == 0) {
                newLevel = value;
                mask |= 1;
            } else if (words[i].equals("player") && words[i+1].equals("score") && (mask & 2) == 0) {
                newScore = value;
                mask |= 2;
            } else return invalid;
        }
        boolean committed = false;
        try {
            long[] state = inspect(live, mask, newLevel, newScore);
            if (state[0] != newLevel || state[1] != newScore)
                throw new IllegalStateException("JVM write readback mismatch");
            String result = snapshot(state);
            committed = true;
            return result;
        } finally {
            if (!committed) inspect(live, mask, priorLevel, priorScore);
        }
    }

    private static String snapshot(long[] state) throws IllegalAccessException {
        int javaLevel = readLevel(), javaScore = readScore();
        if (javaLevel != state[0] || javaScore != state[1]) {
            throw new IllegalStateException("Java and JNI field reads differ");
        }
        boolean launched = playerField != null;
        String root = launched ? "Counter" : "Fixture";
        String player = live.getClass().getName();
        String classes = launched ? "[\"Counter\"]" : "[\"Fixture\",\"Fixture$Player\"]";
        return "{\"pid\":" + ProcessHandle.current().pid() +
            ",\"collections\":" + collections +
            ",\"evidence\":{\"runtime\":\"JVM\",\"javaVersion\":" + Runtime.version().feature() +
            ",\"jvmtiVersion\":" + state[6] + ",\"loadedClasses\":" + state[2] +
            ",\"launch\":" + launched + ",\"classes\":" + classes +
            ",\"fields\":[\"static " + root + ".level:I\",\"" + player + ".score:I\"]" +
            ",\"taggedInstances\":" + state[3] + ",\"tag\":" + state[4] +
            ",\"gcEvents\":" + state[5] + ",\"identity\":" + System.identityHashCode(live) +
            ",\"javaLevel\":" + javaLevel + ",\"javaScore\":" + javaScore + "}" +
            ",\"nodes\":[{\"id\":\"root\",\"name\":\"" + root + "\",\"role\":\"class\"," +
            "\"cells\":{\"level\":" + state[0] + "},\"writable\":[\"level\"]}," +
            "{\"id\":\"player\",\"parent\":\"root\",\"name\":\"" + player + "\"," +
            "\"role\":\"instance\",\"cells\":{\"score\":" + state[1] +
            "},\"writable\":[\"score\"]}]}";
    }

    private static void serve() throws IOException, IllegalAccessException {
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

    public static void main(String[] args) throws IOException, ReflectiveOperationException {
        if (args.length == 0) live = new Player();
        else if (args.length == 1) loadCounter(args[0]);
        else throw new IllegalArgumentException("unexpected arguments");
        int originalScore = readScore(), originalLevel = readLevel();
        discover(live.getClass(), args.length == 1);
        try {
            serve();
        } finally {
            // The VDP bridge normally restores these in reverse receipt order.
            if (readScore() != originalScore || readLevel() != originalLevel)
                inspect(live, 3, originalLevel, originalScore);
            if (readScore() != originalScore || readLevel() != originalLevel)
                throw new IllegalStateException("Could not restore Java fields");
        }
    }
}
