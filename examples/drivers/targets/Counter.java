public class Counter {
    public static int level = 7;
    public static final Counter player = new Counter();
    public int score = 100;

    public static void main(String[] args) {
        player.score += level;
    }
}
