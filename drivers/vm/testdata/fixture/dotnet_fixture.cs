// This source is C# 5 for the in-box csc. dotnet hosts the resulting IL on
// CoreCLR using dotnet-fixture.runtimeconfig.json beside the managed image.
using System;
using System.Diagnostics.Tracing;
using System.Globalization;
using System.IO;
using System.Reflection;
using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using System.Threading;

sealed class Player
{
    public int score = 100;
}

// Subscribe to this runtime's GC keyword. CoreCLR delivers these events on a
// background EventPipe thread, independently from the command and GC thread.
sealed class RuntimeEvents : EventListener
{
    int stops;
    public int Stops { get { return Interlocked.CompareExchange(ref stops, 0, 0); } }

    protected override void OnEventSourceCreated(EventSource source)
    {
        if (source.Name == "Microsoft-Windows-DotNETRuntime")
            EnableEvents(source, EventLevel.Informational, (EventKeywords)1);
    }

    protected override void OnEventWritten(EventWrittenEventArgs e)
    {
        if (e.EventId == 2 && e.EventSource.Name == "Microsoft-Windows-DotNETRuntime")
            Interlocked.Increment(ref stops); // GCEnd / GCStop
    }
}

static class Fixture
{
    [DllImport("kernel32.dll")]
    static extern uint GetCurrentProcessId();

    public static int level = 7;
    static readonly FieldInfo levelField = typeof(Fixture).GetField("level", BindingFlags.Static | BindingFlags.Public);
    static readonly FieldInfo scoreField = typeof(Player).GetField("score", BindingFlags.Instance | BindingFlags.Public);
    static GCHandle player;
    static WeakReference original;
    static int collections;

    static Player Resolve()
    {
        Player target = player.Target as Player;
        if (target == null || !Object.ReferenceEquals(target, original.Target))
            throw new InvalidOperationException("GC handle no longer identifies the original Player");
        return target;
    }

    static void Collect(RuntimeEvents listener)
    {
        int before = GC.CollectionCount(GC.MaxGeneration);
        int priorEvents = listener.Stops;
        GC.Collect(GC.MaxGeneration, GCCollectionMode.Forced, true, true);
        GC.WaitForPendingFinalizers();
        if (GC.CollectionCount(GC.MaxGeneration) <= before)
            throw new InvalidOperationException("Full collection did not complete");
        if (!SpinWait.SpinUntil(delegate { return listener.Stops > priorEvents; }, 1500))
            throw new InvalidOperationException("No CoreCLR GCStop event observed");
        collections++;
    }

    static bool Write(string line)
    {
        string[] words = line.Split(' ');
        int value;
        if (words.Length != 4 || words[0] != "set" ||
            !int.TryParse(words[3], NumberStyles.AllowLeadingSign, CultureInfo.InvariantCulture, out value) ||
            words[3] != value.ToString(CultureInfo.InvariantCulture)) return false;
        FieldInfo field;
        Player owner;
        if (words[1] == "player" && words[2] == "score")
        {
            owner = Resolve();
            field = scoreField;
        }
        else if (words[1] == "root" && words[2] == "level")
        {
            owner = null;
            field = levelField;
        }
        else return false;
        object before = field.GetValue(owner);
        field.SetValue(owner, value);
        if (value != (owner == null ? level : owner.score))
        {
            field.SetValue(owner, before);
            throw new InvalidOperationException("Field write did not reach the managed object");
        }
        return true;
    }

    static string Snapshot(RuntimeEvents listener)
    {
        var target = Resolve();
        int staticValue = (int)levelField.GetValue(null);
        int instanceValue = (int)scoreField.GetValue(target);
        if (staticValue != level || instanceValue != target.score)
            throw new InvalidOperationException("Managed and reflected state disagree");
        return "{\"pid\":" + GetCurrentProcessId() + ",\"collections\":" + collections +
            ",\"evidence\":{\"runtime\":\"CoreCLR " + Environment.Version + "\"" +
            ",\"coreLib\":\"" + typeof(object).Assembly.GetName().Name + "\"" +
            ",\"identity\":\"" + RuntimeHelpers.GetHashCode(target).ToString("X8") + "\"" +
            ",\"gcCount\":" + GC.CollectionCount(GC.MaxGeneration) +
            ",\"gcEvents\":" + listener.Stops +
            ",\"generation\":" + GC.GetGeneration(target) +
            ",\"handleType\":\"Normal\",\"weakRefAlive\":true" +
            ",\"staticField\":\"" + levelField + "\",\"instanceField\":\"" + scoreField + "\"}" +
            ",\"nodes\":[{\"id\":\"root\",\"role\":\"class\",\"name\":\"Fixture\"," +
            "\"cells\":{\"level\":" + staticValue + "},\"writable\":[\"level\"]}," +
            "{\"id\":\"player\",\"parent\":\"root\",\"role\":\"instance\",\"name\":\"Player\"," +
            "\"cells\":{\"score\":" + instanceValue + "},\"writable\":[\"score\"]}]}";
    }

    // Reject a malformed or incomplete command before inspecting a prefix.
    // Input is a private pipe of short ASCII commands, always LF terminated.
    static string ReadLine(Stream input, char[] buffer)
    {
        int length = 0;
        bool bad = false;
        for (;;)
        {
            int ch = input.ReadByte();
            if (ch < 0)
            {
                if (length != 0 || bad) throw new EndOfStreamException();
                return null;
            }
            if (ch == '\n')
            {
                if (length > 0 && buffer[length - 1] == '\r') length--;
                return bad ? "" : new string(buffer, 0, length);
            }
            if (length >= buffer.Length || ch <= 0 || ch > 127) bad = true;
            else buffer[length++] = (char)ch;
        }
    }

    static int Main(string[] args)
    {
        if (args.Length != 0 || typeof(object).Assembly.GetName().Name != "System.Private.CoreLib")
            return 2;
        Thread.CurrentThread.CurrentCulture = CultureInfo.InvariantCulture;
        player = GCHandle.Alloc(new Player(), GCHandleType.Normal);
        try
        {
            original = new WeakReference(player.Target);
            using (var listener = new RuntimeEvents())
            using (var input = new BufferedStream(Console.OpenStandardInput()))
            {
                var buffer = new char[128];
                string line;
                while ((line = ReadLine(input, buffer)) != null)
                {
                    if (line == "gc") Collect(listener);
                    else if (line != "status" && !Write(line))
                    {
                        Console.WriteLine("{\"error\":\"invalid CLR fixture command\"}");
                        Console.Out.Flush();
                        continue;
                    }
                    Console.WriteLine(Snapshot(listener));
                    Console.Out.Flush();
                }
            }
        }
        catch (EndOfStreamException) { return 1; }
        finally
        {
            player.Free();
        }
        return 0;
    }
}
