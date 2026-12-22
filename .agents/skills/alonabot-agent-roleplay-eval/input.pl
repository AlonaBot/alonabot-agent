use strict;
use warnings;
use JSON::PP;
use Encode qw(decode FB_CROAK);

sub read_file {
    open my $file, '<:raw', shift or die $!;
    local $/;
    return scalar <$file>;
}
sub connection {
    my ($name) = @_;
    my $path = $ENV{$name} or die "missing $name\n";
    -f $path && ((stat $path)[2] & 07777) == 0600 or die "$name requires a 0600 file\n";
    my $c = eval { decode_json(read_file($path)) };
    ref($c) eq 'HASH' && keys(%$c) == 3 && !grep {ref($c->{$_}) || !length($c->{$_}) || $c->{$_} =~ /[\r\n]/} qw(Model BaseURL APIKey)
        or die "invalid $name\n";
    $c->{BaseURL} =~ m{^https://[^\s/?#]+(?:/[^?#\s]*)?$}i or die "$name requires an https endpoint\n";
    return $c;
}
my $target = connection('LIVE_CONFIG');
$target->{Judge} = connection('LIVE_JUDGE');
for (qw(ROLE_PROVIDER JUDGE_PROVIDER)) { $ENV{$_} && $ENV{$_} =~ /^[\w.-]+$/ or die "missing provider identity $_\n" }
lc($ENV{ROLE_PROVIDER}) ne lc($ENV{JUDGE_PROVIDER}) or die "same provider\n";
for my $pair (['fish','ROLE_CARD','LIVE_FISH'], ['original','ROLE_ORIGINAL','LIVE_ORIGINAL']) {
    my ($id,$path,$enabled) = @$pair;
    next unless $ENV{$enabled};
    my $raw = read_file($ENV{$path});
    my $card = decode('UTF-8', $raw, FB_CROAK);
    $card =~ /\S/ or die "empty $id card\n";
    $target->{Cards}{$id} = $card;
}
print encode_json($target) or die $!;
