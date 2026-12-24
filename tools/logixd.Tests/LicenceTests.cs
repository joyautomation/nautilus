using System.Text.RegularExpressions;
using Logixd;
using Xunit;

// The probe's licence verdict (#2154): the SDK's "No valid license" is found
// wherever it sits in the failure, and nothing else counts as one.
public class LicenceTests
{
    sealed class OperationFailedException(string m, Exception? inner = null) : Exception(m, inner);

    [Fact]
    public void ALicenceRefusalIsReadWithTheSdksWords()
    {
        Assert.Equal("No valid license", Licence.Refusal(new OperationFailedException("No valid license")));
        Assert.Equal("No valid license", Licence.Refusal(
            new OperationFailedException("Failed to create project.", new Exception("No valid license"))));
        Assert.Equal("no valid LICENCE", Licence.Refusal(new AggregateException(new Exception("x"), new Exception("no valid LICENCE"))));
    }

    [Fact]
    public void AnyOtherFailureIsNot()
    {
        Assert.Null(Licence.Refusal(new TimeoutException("The operation has timed out.")));
        Assert.Null(Licence.Refusal(new OperationFailedException("The request was aborted.")));
    }

    // Program.cs links Rockwell's SDK, so it is read as text: both SDK calls
    // of the probe ask, and the verdict and the exit code use the answer.
    [Fact]
    public void TheProbesVerdictUsesIt()
    {
        var dir = AppContext.BaseDirectory;
        while (!File.Exists(System.IO.Path.Combine(dir, "tools", "logixd", "Program.cs"))) dir = Directory.GetParent(dir)!.FullName;
        var src = File.ReadAllText(System.IO.Path.Combine(dir, "tools", "logixd", "Program.cs"));
        Assert.Equal(2, Regex.Matches(src, @"licence \?\?= Licence\.Refusal\(ex\);").Count);
        Assert.Contains("var usable = typesOk && licence is null;", src);
        Assert.Contains("return (usable, (object)new", src);
        Assert.Matches(@"\n\s+usable,\n", src);
    }
}
