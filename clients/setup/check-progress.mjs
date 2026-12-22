// Progress of a running model check, for the local window only. It names
// the file that the check reads, so it is never stored or shared.
const gib = bytes => `${(bytes / 2 ** 30).toFixed(1)} GiB`;

// progressText names the file that a check reads and how much of the model
// it has read.
export function progressText({file, index, files, bytes, totalBytes}) {
    const share = totalBytes > 0 ? Math.min(100, Math.floor(bytes * 100 / totalBytes)) : 0;
    return `Reading ${file}, file ${index} of ${files}. ${share}% of ${gib(totalBytes)} read.`;
}
