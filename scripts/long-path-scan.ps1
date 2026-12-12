# In-process Win32 \\?\ FindFirstFileW directory scanner for Windows PowerShell 5.1+
# and PowerShell 7+. Avoids MAX_PATH (260-char) failures without spawning external
# processes, and skips reparse points/junctions so directory links cannot loop or
# escape the scan root.

if (-not ('WhaleIsleLongPathScan' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.IO;
using System.Runtime.InteropServices;

public static class WhaleIsleLongPathScan
{
    private static readonly IntPtr INVALID_HANDLE_VALUE = new IntPtr(-1);
    private const uint INVALID_FILE_ATTRIBUTES = 0xFFFFFFFFu;
    private const uint FILE_ATTRIBUTE_DIRECTORY = 0x10u;
    private const uint FILE_ATTRIBUTE_REPARSE_POINT = 0x400u;

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct WIN32_FIND_DATAW
    {
        public uint dwFileAttributes;
        public uint ftCreationTimeLow;
        public uint ftCreationTimeHigh;
        public uint ftLastAccessTimeLow;
        public uint ftLastAccessTimeHigh;
        public uint ftLastWriteTimeLow;
        public uint ftLastWriteTimeHigh;
        public uint nFileSizeHigh;
        public uint nFileSizeLow;
        public uint dwReserved0;
        public uint dwReserved1;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 260)]
        public string cFileName;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 14)]
        public string cAlternateFileName;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr FindFirstFileW(string lpFileName, out WIN32_FIND_DATAW lpFindFileData);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool FindNextFileW(IntPtr hFindFile, out WIN32_FIND_DATAW lpFindFileData);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool FindClose(IntPtr hFindFile);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern uint GetFileAttributesW(string lpFileName);

    private static string NormalizeSegments(string prefix, string remainder)
    {
        string[] raw = remainder.Split(new[] { '\\' }, StringSplitOptions.RemoveEmptyEntries);
        var stack = new List<string>(raw.Length);
        foreach (string part in raw)
        {
            if (part == ".") continue;
            if (part == "..")
            {
                if (stack.Count > 0) stack.RemoveAt(stack.Count - 1);
                continue;
            }
            stack.Add(part);
        }
        return stack.Count == 0 ? prefix : prefix + string.Join("\\", stack);
    }

    private static string ToExtendedPath(string path)
    {
        string p = path.Replace('/', '\\');
        if (p.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase))
        {
            return NormalizeSegments(@"\\?\UNC\", p.Substring(8));
        }
        if (p.StartsWith(@"\\?\", StringComparison.Ordinal))
        {
            string rest = p.Substring(4);
            if (rest.Length >= 3 && char.IsLetter(rest[0]) && rest[1] == ':' && rest[2] == '\\')
            {
                return NormalizeSegments(@"\\?\" + rest.Substring(0, 3), rest.Substring(3));
            }
            return p.TrimEnd('\\');
        }
        if (p.StartsWith(@"\\", StringComparison.Ordinal))
        {
            return NormalizeSegments(@"\\?\UNC\", p.Substring(2));
        }
        if (!(p.Length >= 3 && char.IsLetter(p[0]) && p[1] == ':' && p[2] == '\\'))
        {
            p = Path.GetFullPath(p);
            if (p.StartsWith(@"\\", StringComparison.Ordinal))
            {
                return NormalizeSegments(@"\\?\UNC\", p.Substring(2));
            }
        }
        if (p.Length >= 3 && char.IsLetter(p[0]) && p[1] == ':' && p[2] == '\\')
        {
            return NormalizeSegments(@"\\?\" + p.Substring(0, 3), p.Substring(3));
        }
        return @"\\?\" + p.TrimEnd('\\');
    }

    private static string FromExtendedPath(string ext)
    {
        if (ext.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase))
        {
            return @"\\" + ext.Substring(8);
        }
        if (ext.StartsWith(@"\\?\", StringComparison.Ordinal))
        {
            return ext.Substring(4);
        }
        return ext;
    }

    public static string[] FindNamedDirectories(string rootPath, string targetName)
    {
        if (string.IsNullOrWhiteSpace(rootPath) || string.IsNullOrWhiteSpace(targetName))
        {
            return new string[0];
        }
        bool isPrefix = targetName.EndsWith("*", StringComparison.Ordinal);
        string matchTarget = isPrefix ? targetName.Substring(0, targetName.Length - 1) : targetName;
        if (string.IsNullOrWhiteSpace(matchTarget))
        {
            return new string[0];
        }
        string extRoot = ToExtendedPath(rootPath);
        uint rootAttrs = GetFileAttributesW(extRoot);
        if (rootAttrs == INVALID_FILE_ATTRIBUTES || (rootAttrs & FILE_ATTRIBUTE_DIRECTORY) == 0)
        {
            return new string[0];
        }
        if ((rootAttrs & FILE_ATTRIBUTE_REPARSE_POINT) != 0)
        {
            return new string[0];
        }

        var results = new List<string>();
        var pending = new Stack<string>();
        pending.Push(extRoot);

        while (pending.Count > 0)
        {
            string dir = pending.Pop();
            string pattern = dir.EndsWith("\\", StringComparison.Ordinal) ? dir + "*" : dir + "\\*";
            WIN32_FIND_DATAW data;
            IntPtr handle = FindFirstFileW(pattern, out data);
            if (handle == INVALID_HANDLE_VALUE)
            {
                continue;
            }
            try
            {
                do
                {
                    string name = data.cFileName;
                    if (name == "." || name == "..")
                    {
                        continue;
                    }
                    uint attrs = data.dwFileAttributes;
                    if ((attrs & FILE_ATTRIBUTE_DIRECTORY) == 0)
                    {
                        continue;
                    }
                    string child = dir.EndsWith("\\", StringComparison.Ordinal) ? dir + name : dir + "\\" + name;
                    bool matched = isPrefix
                        ? name.StartsWith(matchTarget, StringComparison.OrdinalIgnoreCase)
                        : string.Equals(name, matchTarget, StringComparison.OrdinalIgnoreCase);
                    if (matched)
                    {
                        results.Add(FromExtendedPath(child));
                    }
                    if ((attrs & FILE_ATTRIBUTE_REPARSE_POINT) != 0)
                    {
                        continue;
                    }
                    pending.Push(child);
                }
                while (FindNextFileW(handle, out data));
            }
            finally
            {
                FindClose(handle);
            }
        }
        return results.ToArray();
    }
}
'@
}

function Find-LongPathDirectories {
    param(
        [Parameter(Mandatory = $true)][string]$RootPath,
        [string]$DirectoryName = 'EBWebView'
    )
    return @([WhaleIsleLongPathScan]::FindNamedDirectories($RootPath, $DirectoryName))
}
